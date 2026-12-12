package api_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/wandealves/nexora/ai-platform-api/internal/api"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/agentfiles"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/agents"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/approvals"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/billing"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/conversations"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/identity"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/memories"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/organizations"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/providers"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/runs"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/tasks"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/egress"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/secrets"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/testutil/pgtest"
)

const allowedOrigin = "http://localhost:3000"

type authEnv struct {
	srv      *httptest.Server
	adminURL string
	tokens   *identity.Tokens
	rdb      *redis.Client     // nil sem TEST_REDIS_ADDR
	pub      *fakePublisher    // comandos que a API enviaria ao engine
	runs     *runs.Service     // dispatcher, chamado direto nos testes
	ctxPub   ed25519.PublicKey // valida o context token
	emb      *fakeEmbedder     // embeddings determinísticos (podem cair)
	files    *fakeFiles        // sandbox-runner em memória
	approvals *approvals.Service
}

// newAuthEnv sobe a API completa sobre um banco temporário migrado. Com
// withRedis, liga o rate limit no Redis de TEST_REDIS_ADDR (ou pula o teste).
func newAuthEnv(t *testing.T, withRedis bool) authEnv {
	t.Helper()
	return newEnv(t, withRedis, nil)
}

// newEnv é newAuthEnv com hosts internos liberados para os provedores.
func newEnv(t *testing.T, withRedis bool, allowedHosts []string) authEnv {
	t.Helper()
	adminURL := pgtest.NewDatabase(t)
	pgtest.Migrate(t, adminURL, "up")
	ctx := context.Background()
	pool, err := db.NewPool(ctx, pgtest.RoleURL(t, adminURL, "nexora_api"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	var limiter identity.Limiter
	if withRedis {
		addr := os.Getenv("TEST_REDIS_ADDR")
		if addr == "" {
			t.Skip("TEST_REDIS_ADDR não definido; teste de rate limit pulado")
		}
		rdb := redis.NewClient(&redis.Options{Addr: addr})
		t.Cleanup(func() { _ = rdb.Close() })
		limiter = identity.NewRedisLimiter(rdb, "test:"+randomHex()+":")
	}

	tokens := newTokens(t)
	svc := identity.NewService(pool, tokens, limiter, identity.Config{RefreshTTL: 24 * time.Hour}, discardLogger())
	keyring, err := secrets.NewKeyring("t1", map[string][]byte{"t1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := egress.NewPolicy(allowedHosts)
	if err != nil {
		t.Fatal(err)
	}
	// Conversas usam o Redis de TEST_REDIS_ADDR; sem ele, um cliente que
	// nunca conecta (os testes de conversa pulam antes de usá-lo).
	var rdb *redis.Client
	rdbAddr := os.Getenv("TEST_REDIS_ADDR")
	if rdbAddr == "" {
		rdbAddr = "127.0.0.1:1"
	} else {
		rdb = redis.NewClient(&redis.Options{Addr: rdbAddr})
		t.Cleanup(func() { _ = rdb.Close() })
	}
	convRedis := rdb
	if convRedis == nil {
		convRedis = redis.NewClient(&redis.Options{Addr: rdbAddr})
		t.Cleanup(func() { _ = convRedis.Close() })
	}
	ctxPub, ctxPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := runs.NewContextSigner(ctxPriv)
	if err != nil {
		t.Fatal(err)
	}
	pub := &fakePublisher{}
	runSvc := runs.NewService(pool, convRedis, pub, signer, discardLogger())
	emb := &fakeEmbedder{}
	files := newFakeFiles()
	approvalSvc := approvals.NewService(pool, runSvc, discardLogger())

	h, err := api.NewServer(api.Deps{
		Log:           discardLogger(),
		DB:            pool,
		Tokens:        tokens,
		Identity:      identity.NewHandlers(svc, true, []string{allowedOrigin}),
		Providers:     providers.NewHandlers(providers.NewService(pool, keyring, policy, discardLogger())),
		Agents:        agents.NewHandlers(agents.NewService(pool, discardLogger())),
		Conversations: conversations.NewHandlers(conversations.NewService(pool, convRedis, runSvc, discardLogger()), runSvc),
		Organizations: organizations.NewHandlers(pool),
		Tasks:         tasks.NewHandlers(tasks.NewService(pool, convRedis, runSvc, discardLogger())),
		Memories:      memories.NewHandlers(memories.NewService(pool, emb, discardLogger())),
		Billing:       billing.NewHandlers(billing.NewService(pool)),
		AgentFiles:    agentfiles.NewHandlers(pool, files, discardLogger()),
		Approvals:     approvals.NewHandlers(approvalSvc),
	}).Handler()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return authEnv{srv: srv, adminURL: adminURL, tokens: tokens, rdb: rdb, pub: pub, runs: runSvc, ctxPub: ctxPub, emb: emb, files: files, approvals: approvalSvc}
}

type result struct {
	status int
	header http.Header
	body   map[string]any
	cookie *http.Cookie
}

func (e authEnv) do(t *testing.T, method, path, bearer string, cookie *http.Cookie, body any, headers ...string) result {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != nil {
		req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	r := result{status: resp.StatusCode, header: resp.Header}
	_ = json.NewDecoder(resp.Body).Decode(&r.body)
	for _, c := range resp.Cookies() {
		if c.Name == identity.RefreshCookieName {
			r.cookie = c
		}
	}
	return r
}

func register(t *testing.T, e authEnv, email string) result {
	t.Helper()
	r := e.do(t, "POST", "/api/v1/auth/register", "", nil, map[string]string{
		"name": "Ana", "email": email, "password": "uma-senha-bem-longa", "organization_name": "Empresa da Ana",
	})
	if r.status != http.StatusCreated {
		t.Fatalf("register: status %d %v", r.status, r.body)
	}
	return r
}

func TestAuthFullFlowWithRefreshRotationAndReuseDetection(t *testing.T) {
	e := newAuthEnv(t, false)

	reg := register(t, e, "ana@exemplo.com")
	c := reg.cookie
	if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/api/v1/auth" {
		t.Fatalf("cookie de refresh inesperado: %+v", c)
	}
	if _, leaked := reg.body["refresh_token"]; leaked {
		t.Fatal("refresh token não pode ir no corpo")
	}
	access := reg.body["access_token"].(string)

	me := e.do(t, "GET", "/api/v1/me", access, nil, nil)
	if me.status != 200 || me.body["user"].(map[string]any)["email"] != "ana@exemplo.com" || me.body["role"] != "organization_owner" {
		t.Fatalf("/me: %d %v", me.status, me.body)
	}

	// Rotação: novo cookie, e o antigo deixa de valer.
	r1 := e.do(t, "POST", "/api/v1/auth/refresh", "", c, nil, "Origin", allowedOrigin)
	if r1.status != 200 || r1.cookie == nil || r1.cookie.Value == c.Value {
		t.Fatalf("refresh: %d cookie=%v", r1.status, r1.cookie)
	}

	// Reuso do cookie antigo: 401 e a família inteira cai (o novo também).
	if r := e.do(t, "POST", "/api/v1/auth/refresh", "", c, nil); r.status != 401 || r.body["code"] != "invalid_refresh_token" {
		t.Fatalf("reuso aceito: %d %v", r.status, r.body)
	}
	if r := e.do(t, "POST", "/api/v1/auth/refresh", "", r1.cookie, nil); r.status != 401 {
		t.Fatalf("token novo continuou válido após reuso: %d", r.status)
	}

	assertAudit(t, e, "auth.register", "auth.refresh_reuse_detected")
	assertNoRawRefreshStored(t, e, c.Value, r1.cookie.Value)
}

func TestLogoutRevokesSessionAndClearsCookie(t *testing.T) {
	e := newAuthEnv(t, false)
	register(t, e, "ana@exemplo.com")

	login := e.do(t, "POST", "/api/v1/auth/login", "", nil, map[string]string{"email": "ANA@exemplo.com", "password": "uma-senha-bem-longa"})
	if login.status != 200 || login.cookie == nil {
		t.Fatalf("login: %d %v", login.status, login.body)
	}

	out := e.do(t, "POST", "/api/v1/auth/logout", "", login.cookie, nil)
	if out.status != 204 || out.cookie == nil || out.cookie.MaxAge >= 0 {
		t.Fatalf("logout: %d cookie=%+v", out.status, out.cookie)
	}
	if r := e.do(t, "POST", "/api/v1/auth/refresh", "", login.cookie, nil); r.status != 401 {
		t.Fatalf("refresh após logout: %d", r.status)
	}
	// Logout sem cookie ou com cookie inválido também é 204.
	if r := e.do(t, "POST", "/api/v1/auth/logout", "", &http.Cookie{Name: identity.RefreshCookieName, Value: "x"}, nil); r.status != 204 {
		t.Fatalf("logout com cookie inválido: %d", r.status)
	}
}

func TestLoginFailuresAreIndistinguishable(t *testing.T) {
	e := newAuthEnv(t, false)
	register(t, e, "ana@exemplo.com")

	wrongPass := e.do(t, "POST", "/api/v1/auth/login", "", nil, map[string]string{"email": "ana@exemplo.com", "password": "senha-errada-123"})
	unknown := e.do(t, "POST", "/api/v1/auth/login", "", nil, map[string]string{"email": "nao@existe.com", "password": "senha-errada-123"})
	if wrongPass.status != 401 || unknown.status != 401 {
		t.Fatalf("status: %d / %d", wrongPass.status, unknown.status)
	}
	a, _ := json.Marshal(wrongPass.body)
	b, _ := json.Marshal(unknown.body)
	if string(a) != string(b) {
		t.Fatalf("respostas diferentes revelam o e-mail:\n%s\n%s", a, b)
	}
}

func TestRegisterValidationAndDuplicateEmail(t *testing.T) {
	e := newAuthEnv(t, false)
	register(t, e, "ana@exemplo.com")

	dup := e.do(t, "POST", "/api/v1/auth/register", "", nil, map[string]string{
		"name": "Outra", "email": "Ana@Exemplo.com", "password": "uma-senha-bem-longa", "organization_name": "X",
	})
	if dup.status != 409 || dup.body["code"] != "email_taken" {
		t.Fatalf("duplicado: %d %v", dup.status, dup.body)
	}

	bad := e.do(t, "POST", "/api/v1/auth/register", "", nil, map[string]string{
		"name": "", "email": "invalido", "password": "curta", "organization_name": "",
	})
	if bad.status != 400 || bad.body["code"] != "validation_failed" || len(bad.body["errors"].([]any)) != 4 {
		t.Fatalf("validação: %d %v", bad.status, bad.body)
	}
}

func TestRefreshRejectsForeignOrigin(t *testing.T) {
	e := newAuthEnv(t, false)
	reg := register(t, e, "ana@exemplo.com")
	r := e.do(t, "POST", "/api/v1/auth/refresh", "", reg.cookie, nil, "Origin", "https://site-malicioso.example")
	if r.status != 403 || r.body["code"] != "origin_not_allowed" {
		t.Fatalf("origin estranho: %d %v", r.status, r.body)
	}
	// O token não foi consumido.
	if r := e.do(t, "POST", "/api/v1/auth/refresh", "", reg.cookie, nil, "Origin", allowedOrigin); r.status != 200 {
		t.Fatalf("refresh legítimo depois: %d", r.status)
	}
}

func TestConcurrentRefreshWithSameCookieOnlyOneWins(t *testing.T) {
	e := newAuthEnv(t, false)
	reg := register(t, e, "ana@exemplo.com")

	const n = 5
	statuses := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i] = e.do(t, "POST", "/api/v1/auth/refresh", "", reg.cookie, nil).status
		}()
	}
	wg.Wait()
	ok := 0
	for _, s := range statuses {
		if s == 200 {
			ok++
		}
	}
	if ok > 1 {
		t.Fatalf("mais de um refresh concorrente com o mesmo token teve sucesso: %v", statuses)
	}
}

func TestMeIsIsolatedBetweenOrganizations(t *testing.T) {
	e := newAuthEnv(t, false)
	a := register(t, e, "ana@exemplo.com")
	b := register(t, e, "bia@exemplo.com")

	meA := e.do(t, "GET", "/api/v1/me", a.body["access_token"].(string), nil, nil)
	meB := e.do(t, "GET", "/api/v1/me", b.body["access_token"].(string), nil, nil)
	orgA := meA.body["organization"].(map[string]any)["id"]
	orgB := meB.body["organization"].(map[string]any)["id"]
	if meA.body["user"].(map[string]any)["email"] != "ana@exemplo.com" ||
		meB.body["user"].(map[string]any)["email"] != "bia@exemplo.com" || orgA == orgB {
		t.Fatalf("/me misturou tenants: %v / %v", meA.body, meB.body)
	}
}

func TestTokenForUnknownMembershipIsRejected(t *testing.T) {
	e := newAuthEnv(t, false)
	// Token bem assinado, mas de um usuário/organização que não existe:
	// o RLS e o perfil não encontram nada → 401, nunca dados de outro.
	raw, err := e.tokens.Issue(somePrincipal())
	if err != nil {
		t.Fatal(err)
	}
	r := e.do(t, "GET", "/api/v1/me", raw, nil, nil)
	if r.status != 401 || r.body["code"] != "inactive_account" {
		t.Fatalf("status = %d %v", r.status, r.body)
	}
}

func TestLoginRateLimit(t *testing.T) {
	e := newAuthEnv(t, true)
	register(t, e, "ana@exemplo.com")

	var last result
	for range 11 {
		last = e.do(t, "POST", "/api/v1/auth/login", "", nil, map[string]string{"email": "ana@exemplo.com", "password": "senha-errada-123"})
	}
	if last.status != 429 || last.body["code"] != "too_many_attempts" {
		t.Fatalf("11ª tentativa: %d %v", last.status, last.body)
	}
	if s, err := strconv.Atoi(last.header.Get("Retry-After")); err != nil || s <= 0 || s > 15*60 {
		t.Fatalf("Retry-After = %q", last.header.Get("Retry-After"))
	}
	// Mesmo com a senha certa, continua bloqueado até a janela acabar.
	ok := e.do(t, "POST", "/api/v1/auth/login", "", nil, map[string]string{"email": "ana@exemplo.com", "password": "uma-senha-bem-longa"})
	if ok.status != 429 {
		t.Fatalf("login durante bloqueio: %d", ok.status)
	}
}

// ------------------------------------------------------------- helpers

func assertAudit(t *testing.T, e authEnv, actions ...string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for _, a := range actions {
		var n int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = $1`, a).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Errorf("audit_logs sem a ação %s", a)
		}
	}
}

func assertNoRawRefreshStored(t *testing.T, e authEnv, raws ...string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for _, raw := range raws {
		var n int
		err := conn.QueryRow(ctx,
			`SELECT count(*) FROM refresh_tokens WHERE encode(token_hash, 'escape') LIKE '%' || $1 || '%'`, raw).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatal("refresh token gravado em claro")
		}
	}
}

func somePrincipal() tenancy.Principal {
	return tenancy.Principal{OrganizationID: uuid.New(), UserID: uuid.New(), Role: "member"}
}

func randomHex() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
