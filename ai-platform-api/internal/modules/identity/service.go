package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/unicode/norm"

	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

var (
	ErrInvalidCredentials = errors.New("identity: credenciais inválidas")
	ErrEmailTaken         = errors.New("identity: e-mail já cadastrado")
	ErrInvalidRefresh     = errors.New("identity: refresh token inválido")
	ErrInactiveAccount    = errors.New("identity: conta ou vínculo inativo")
)

// ValidationError lista os campos inválidos de uma requisição.
type ValidationError struct{ Fields []httpx.FieldError }

func (e *ValidationError) Error() string { return "identity: dados inválidos" }

// RateLimitedError indica tentativas demais; RetryAfter é quando tentar de novo.
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string { return "identity: tentativas demais" }

// Limites de tentativas (janela fixa).
const (
	loginPerEmail    = 10
	loginPerIP       = 50
	loginWindow      = 15 * time.Minute
	registerPerIP    = 20
	registerWindow   = time.Hour
	minPasswordRunes = 12
	maxPasswordRunes = 128
)

type Config struct {
	RefreshTTL time.Duration
}

type Service struct {
	pool    *pgxpool.Pool
	tokens  *Tokens
	limiter Limiter // opcional: nil desliga o rate limit
	cfg     Config
	log     *slog.Logger
	now     func() time.Time
}

func NewService(pool *pgxpool.Pool, tokens *Tokens, limiter Limiter, cfg Config, log *slog.Logger) *Service {
	return &Service{pool: pool, tokens: tokens, limiter: limiter, cfg: cfg, log: log, now: time.Now}
}

// Profile é o usuário autenticado com sua organização e papel.
type Profile struct {
	UserID         uuid.UUID
	UserName       string
	UserEmail      string
	UserCreatedAt  time.Time
	OrganizationID uuid.UUID
	OrgName        string
	OrgSlug        string
	OrgCreatedAt   time.Time
	Role           string
}

func (p Profile) principal() tenancy.Principal {
	return tenancy.Principal{OrganizationID: p.OrganizationID, UserID: p.UserID, Role: p.Role}
}

// Session é o resultado de register, login e refresh.
type Session struct {
	AccessToken    string
	ExpiresIn      time.Duration
	RefreshToken   string // vai só para o cookie
	RefreshExpires time.Time
	Profile        Profile
}

type RegisterInput struct {
	Name             string
	Email            string
	Password         string
	OrganizationName string
}

// ------------------------------------------------------------- register

func (s *Service) Register(ctx context.Context, in RegisterInput) (Session, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.OrganizationName = strings.TrimSpace(in.OrganizationName)
	email, verr := validateRegister(&in)
	if verr != nil {
		return Session{}, verr
	}
	meta := httpx.MetaFromContext(ctx)
	if err := s.limit(ctx, "register:ip:"+meta.ClientIP, registerPerIP, registerWindow); err != nil {
		return Session{}, err
	}

	hash, err := HashPassword(in.Password)
	if err != nil {
		return Session{}, err
	}

	var userID, orgID uuid.UUID
	for attempt := 0; ; attempt++ {
		err = s.pool.QueryRow(ctx,
			`SELECT user_id, organization_id, workspace_id FROM auth_register($1, $2, $3, $4, $5)`,
			in.Name, email, hash, in.OrganizationName, newSlug(in.OrganizationName),
		).Scan(&userID, &orgID, new(uuid.UUID))
		if constraint := uniqueViolation(err); constraint == "users_email_key" {
			return Session{}, ErrEmailTaken
		} else if constraint == "organizations_slug_key" && attempt < 3 {
			continue // sufixo aleatório colidiu: tenta outro
		}
		break
	}
	if err != nil {
		return Session{}, fmt.Errorf("identity: registrar: %w", err)
	}

	return s.startSession(ctx, tenancy.Principal{OrganizationID: orgID, UserID: userID}, "register")
}

func validateRegister(in *RegisterInput) (string, *ValidationError) {
	var fields []httpx.FieldError
	add := func(f, m string) { fields = append(fields, httpx.FieldError{Field: f, Message: m}) }

	if n := utf8.RuneCountInString(in.Name); n < 1 || n > 120 {
		add("name", "deve ter entre 1 e 120 caracteres")
	}
	if n := utf8.RuneCountInString(in.OrganizationName); n < 1 || n > 120 {
		add("organization_name", "deve ter entre 1 e 120 caracteres")
	}
	email, ok := normalizeEmail(in.Email)
	if !ok {
		add("email", "e-mail inválido")
	}
	if n := utf8.RuneCountInString(in.Password); n < minPasswordRunes || n > maxPasswordRunes {
		add("password", fmt.Sprintf("deve ter entre %d e %d caracteres", minPasswordRunes, maxPasswordRunes))
	}
	if len(fields) > 0 {
		return "", &ValidationError{Fields: fields}
	}
	return email, nil
}

// ---------------------------------------------------------------- login

func (s *Service) Login(ctx context.Context, emailIn, password string) (Session, error) {
	email, ok := normalizeEmail(emailIn)
	if !ok || password == "" || utf8.RuneCountInString(password) > maxPasswordRunes {
		return Session{}, ErrInvalidCredentials
	}
	meta := httpx.MetaFromContext(ctx)
	if err := s.limit(ctx, "login:ip:"+meta.ClientIP, loginPerIP, loginWindow); err != nil {
		return Session{}, err
	}
	if err := s.limit(ctx, "login:email:"+digest(email), loginPerEmail, loginWindow); err != nil {
		return Session{}, err
	}

	var (
		userID   uuid.UUID
		pwHash   string
		disabled bool
		orgID    *uuid.UUID
	)
	err := s.pool.QueryRow(ctx,
		`SELECT user_id, password_hash, disabled, organization_id FROM auth_find_user_by_email($1)`, email,
	).Scan(&userID, &pwHash, &disabled, &orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		_, _ = VerifyPassword(password, dummyHash) // mesmo custo de tempo
		s.log.InfoContext(ctx, "login_failed", slog.String("reason", "unknown_email"))
		return Session{}, ErrInvalidCredentials
	}
	if err != nil {
		return Session{}, fmt.Errorf("identity: buscar usuário: %w", err)
	}

	match, err := VerifyPassword(password, pwHash)
	if err != nil {
		return Session{}, fmt.Errorf("identity: verificar senha: %w", err)
	}
	if !match || disabled || orgID == nil {
		s.log.InfoContext(ctx, "login_failed", slog.String("user_id", userID.String()))
		return Session{}, ErrInvalidCredentials
	}

	return s.startSession(ctx, tenancy.Principal{OrganizationID: *orgID, UserID: userID}, "login")
}

// startSession abre uma nova família de refresh tokens e emite o access token.
func (s *Service) startSession(ctx context.Context, p tenancy.Principal, action string) (Session, error) {
	raw, hash, err := newRefreshToken()
	if err != nil {
		return Session{}, err
	}
	expires := s.now().Add(s.cfg.RefreshTTL)

	var profile Profile
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		profile, err = loadActiveProfile(ctx, q, p)
		if err != nil {
			return err
		}
		if _, err := q.InsertRefreshToken(ctx, store.InsertRefreshTokenParams{
			OrganizationID: p.OrganizationID,
			UserID:         p.UserID,
			FamilyID:       uuid.New(),
			TokenHash:      hash,
			ExpiresAt:      expires,
		}); err != nil {
			return err
		}
		return audit(ctx, q, p, action, "succeeded", nil)
	})
	if err != nil {
		return Session{}, err
	}
	return s.issue(profile, raw, expires)
}

// -------------------------------------------------------------- refresh

func (s *Service) Refresh(ctx context.Context, raw string) (Session, error) {
	rec, err := s.findRefresh(ctx, raw)
	if err != nil {
		return Session{}, err
	}
	p := tenancy.Principal{OrganizationID: rec.orgID, UserID: rec.userID}

	if rec.revokedAt != nil {
		if rec.replacedBy != nil {
			// Token já trocado sendo usado de novo: alguém tem uma cópia.
			s.revokeFamily(ctx, p, rec.familyID, "refresh_reuse_detected")
		}
		return Session{}, ErrInvalidRefresh
	}
	if !s.now().Before(rec.expiresAt) {
		return Session{}, ErrInvalidRefresh
	}

	newRaw, newHash, err := newRefreshToken()
	if err != nil {
		return Session{}, err
	}
	expires := s.now().Add(s.cfg.RefreshTTL)

	var profile Profile
	errReuse := errors.New("reuso")
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		profile, err = loadActiveProfile(ctx, q, p)
		if err != nil {
			return err
		}
		newID, err := q.InsertRefreshToken(ctx, store.InsertRefreshTokenParams{
			OrganizationID: p.OrganizationID,
			UserID:         p.UserID,
			FamilyID:       rec.familyID,
			TokenHash:      newHash,
			ExpiresAt:      expires,
		})
		if err != nil {
			return err
		}
		n, err := q.RotateRefreshToken(ctx, store.RotateRefreshTokenParams{ReplacedBy: &newID, ID: rec.id})
		if err != nil {
			return err
		}
		if n == 0 {
			return errReuse // outra requisição trocou este token primeiro
		}
		return nil
	})
	switch {
	case errors.Is(err, errReuse):
		s.revokeFamily(ctx, p, rec.familyID, "refresh_reuse_detected")
		return Session{}, ErrInvalidRefresh
	case errors.Is(err, ErrInactiveAccount):
		s.revokeFamily(ctx, p, rec.familyID, "refresh_inactive_account")
		return Session{}, ErrInvalidRefresh
	case err != nil:
		return Session{}, err
	}
	return s.issue(profile, newRaw, expires)
}

// --------------------------------------------------------------- logout

// Logout revoga a família do token, se ele existir. Nunca falha por token
// inválido: o objetivo (não haver sessão) já está cumprido.
func (s *Service) Logout(ctx context.Context, raw string) error {
	rec, err := s.findRefresh(ctx, raw)
	if errors.Is(err, ErrInvalidRefresh) {
		return nil
	}
	if err != nil {
		return err
	}
	p := tenancy.Principal{OrganizationID: rec.orgID, UserID: rec.userID}
	return db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if _, err := q.RevokeRefreshFamily(ctx, rec.familyID); err != nil {
			return err
		}
		return audit(ctx, q, p, "logout", "succeeded", nil)
	})
}

// ------------------------------------------------------------------- me

func (s *Service) Me(ctx context.Context, p tenancy.Principal) (Profile, error) {
	var profile Profile
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		profile, err = loadActiveProfile(ctx, store.New(tx), p)
		return err
	})
	return profile, err
}

// -------------------------------------------------------------- helpers

type refreshRecord struct {
	id, orgID, userID, familyID uuid.UUID
	expiresAt                   time.Time
	replacedBy                  *uuid.UUID
	revokedAt                   *time.Time
}

func (s *Service) findRefresh(ctx context.Context, raw string) (refreshRecord, error) {
	if raw == "" || len(raw) > 256 {
		return refreshRecord{}, ErrInvalidRefresh
	}
	var r refreshRecord
	err := s.pool.QueryRow(ctx,
		`SELECT id, organization_id, user_id, family_id, expires_at, replaced_by, revoked_at
		 FROM auth_find_refresh_token($1)`, hashRefreshToken(raw),
	).Scan(&r.id, &r.orgID, &r.userID, &r.familyID, &r.expiresAt, &r.replacedBy, &r.revokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrInvalidRefresh
	}
	if err != nil {
		return r, fmt.Errorf("identity: buscar refresh token: %w", err)
	}
	return r, nil
}

func (s *Service) revokeFamily(ctx context.Context, p tenancy.Principal, family uuid.UUID, action string) {
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if _, err := q.RevokeRefreshFamily(ctx, family); err != nil {
			return err
		}
		return audit(ctx, q, p, action, "denied", map[string]string{"family_id": family.String()})
	})
	if err != nil {
		s.log.ErrorContext(ctx, "revoke_refresh_family_failed", slog.String("error", err.Error()))
		return
	}
	s.log.WarnContext(ctx, action, slog.String("user_id", p.UserID.String()), slog.String("family_id", family.String()))
}

func (s *Service) issue(profile Profile, refreshRaw string, refreshExpires time.Time) (Session, error) {
	access, err := s.tokens.Issue(profile.principal())
	if err != nil {
		return Session{}, err
	}
	return Session{
		AccessToken:    access,
		ExpiresIn:      s.tokens.TTL(),
		RefreshToken:   refreshRaw,
		RefreshExpires: refreshExpires,
		Profile:        profile,
	}, nil
}

func (s *Service) limit(ctx context.Context, key string, limit int, window time.Duration) error {
	if s.limiter == nil {
		return nil
	}
	ok, retry, err := s.limiter.Allow(ctx, key, limit, window)
	if err != nil {
		// Redis fora do ar não derruba o login; fica registrado para alerta.
		s.log.WarnContext(ctx, "rate_limit_unavailable", slog.String("error", err.Error()))
		return nil
	}
	if !ok {
		return &RateLimitedError{RetryAfter: retry}
	}
	return nil
}

func loadActiveProfile(ctx context.Context, q *store.Queries, p tenancy.Principal) (Profile, error) {
	row, err := q.GetSessionProfile(ctx, store.GetSessionProfileParams{OrganizationID: p.OrganizationID, UserID: p.UserID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, ErrInactiveAccount
	}
	if err != nil {
		return Profile{}, err
	}
	if row.DisabledAt != nil || row.BlockedAt != nil {
		return Profile{}, ErrInactiveAccount
	}
	return Profile{
		UserID:         row.UserID,
		UserName:       row.UserName,
		UserEmail:      row.UserEmail,
		UserCreatedAt:  row.UserCreatedAt,
		OrganizationID: row.OrganizationID,
		OrgName:        row.OrganizationName,
		OrgSlug:        row.OrganizationSlug,
		OrgCreatedAt:   row.OrganizationCreatedAt,
		Role:           string(row.Role),
	}, nil
}

func audit(ctx context.Context, q *store.Queries, p tenancy.Principal, action, outcome string, meta map[string]string) error {
	if meta == nil {
		meta = map[string]string{}
	}
	if ip := httpx.MetaFromContext(ctx).ClientIP; ip != "" {
		meta["ip"] = ip
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	user := p.UserID
	return q.InsertAuditLog(ctx, store.InsertAuditLogParams{
		OrganizationID: p.OrganizationID,
		ActorUserID:    &user,
		ActorType:      "user",
		Action:         "auth." + action,
		ResourceType:   "session",
		Outcome:        outcome,
		Metadata:       raw,
	})
}

func normalizeEmail(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 254 {
		return "", false
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s || addr.Name != "" {
		return "", false
	}
	return strings.ToLower(s), true
}

// digest evita guardar o e-mail em claro nas chaves do Redis.
func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:12])
}

// newSlug gera "nome-normalizado-xxxxxx" no formato aceito pela tabela.
func newSlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range norm.NFD.String(strings.ToLower(name)) {
		switch {
		case unicode.Is(unicode.Mn, r):
			// remove acentos
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	base := strings.Trim(b.String(), "-")
	if len(base) > 40 {
		base = strings.Trim(base[:40], "-")
	}
	if base == "" {
		base = "org"
	}
	return base + "-" + randomSuffix(6)
}

func randomSuffix(n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	for i := range buf {
		buf[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(buf)
}

func uniqueViolation(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName
	}
	return ""
}
