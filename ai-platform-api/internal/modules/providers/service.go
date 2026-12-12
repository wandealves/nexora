// Package providers cadastra provedores de LLM, suas credenciais e modelos, e
// testa a conexão com eles respeitando a política de egress.
package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/egress"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/secrets"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

var (
	ErrNotFound    = errors.New("providers: não encontrado")
	ErrInUse       = errors.New("providers: em uso por agente")
	ErrModelExists = errors.New("providers: modelo já cadastrado neste provedor")
)

// ValidationError lista os campos inválidos de uma requisição.
type ValidationError struct{ Fields []httpx.FieldError }

func (e *ValidationError) Error() string { return "providers: dados inválidos" }

type Service struct {
	pool   *pgxpool.Pool
	keys   *secrets.Keyring
	egress *egress.Policy
	tester *tester
	log    *slog.Logger
}

func NewService(pool *pgxpool.Pool, keys *secrets.Keyring, policy *egress.Policy, log *slog.Logger) *Service {
	return &Service{pool: pool, keys: keys, egress: policy, tester: newTester(policy), log: log}
}

// Provider é a linha do banco; a API key nunca sai daqui.
type Provider = store.GetProviderRow

// Model é a linha do banco com os preços em texto decimal.
type Model = store.GetModelRow

// ============================================================ provedores

type providerFields struct {
	name    string
	typ     store.ProviderType
	baseURL string
	timeout int32
	apiKey  *string // nil: não mexe; "": remove
}

func (s *Service) validateProvider(in gen.ProviderInput) (providerFields, error) {
	var v validator
	f := providerFields{name: strings.TrimSpace(in.Name), typ: store.ProviderType(in.Type), timeout: 60, apiKey: in.ApiKey}

	v.length("name", f.name, 1, 120)
	if f.typ != store.ProviderTypeOpenaiCompatible && f.typ != store.ProviderTypeOllama {
		v.add("type", "use openai_compatible ou ollama")
	}
	url, err := s.egress.ValidateBaseURL(in.BaseUrl)
	var uerr *egress.URLError
	switch {
	case errors.As(err, &uerr):
		v.add("base_url", uerr.Reason)
	case err != nil:
		return f, err
	}
	f.baseURL = url
	if in.TimeoutSeconds != nil {
		if *in.TimeoutSeconds < 1 || *in.TimeoutSeconds > 600 {
			v.add("timeout_seconds", "deve estar entre 1 e 600")
		} else {
			f.timeout = int32(*in.TimeoutSeconds)
		}
	}
	if k := in.ApiKey; k != nil && *k != "" {
		if len(*k) > 4096 {
			v.add("api_key", "deve ter no máximo 4096 caracteres")
		} else if strings.TrimSpace(*k) != *k || strings.ContainsFunc(*k, unicode.IsControl) {
			v.add("api_key", "não pode ter espaços nas pontas nem caracteres de controle")
		}
	}
	return f, v.err()
}

func (s *Service) ListProviders(ctx context.Context, p tenancy.Principal, page httpx.Page) ([]Provider, *string, error) {
	var rows []store.ListProvidersRow
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		rows, err = store.New(tx).ListProviders(ctx, store.ListProvidersParams{Before: page.Before, RowLimit: page.FetchLimit()})
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, next := httpx.Next(page, rows, func(r store.ListProvidersRow) uuid.UUID { return r.ID })
	out := make([]Provider, len(rows))
	for i, r := range rows {
		out[i] = Provider(r)
	}
	return out, next, nil
}

func (s *Service) GetProvider(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Provider, error) {
	var out Provider
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		out, err = store.New(tx).GetProvider(ctx, id)
		return notFound(err)
	})
	return out, err
}

func (s *Service) CreateProvider(ctx context.Context, p tenancy.Principal, in gen.ProviderInput) (Provider, error) {
	f, err := s.validateProvider(in)
	if err != nil {
		return Provider{}, err
	}
	var out Provider
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		var credID *uuid.UUID
		if f.apiKey != nil && *f.apiKey != "" {
			id, err := s.storeCredential(ctx, q, p, *f.apiKey)
			if err != nil {
				return err
			}
			credID = &id
		}
		row, err := q.InsertProvider(ctx, store.InsertProviderParams{
			OrganizationID: p.OrganizationID, OwnerUserID: p.UserID,
			Name: f.name, Type: f.typ, BaseUrl: f.baseURL, CredentialID: credID, TimeoutSeconds: f.timeout,
		})
		if err != nil {
			return err
		}
		out = Provider(row)
		return audit(ctx, q, p, "provider.created", "provider", out.ID, "succeeded", map[string]any{"has_api_key": credID != nil})
	})
	return out, err
}

func (s *Service) UpdateProvider(ctx context.Context, p tenancy.Principal, id uuid.UUID, in gen.ProviderInput) (Provider, error) {
	f, err := s.validateProvider(in)
	if err != nil {
		return Provider{}, err
	}
	var out Provider
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		cur, err := q.GetProvider(ctx, id)
		if err != nil {
			return notFound(err)
		}
		credID, old, keyChange := cur.CredentialID, (*uuid.UUID)(nil), "unchanged"
		if f.apiKey != nil {
			old, credID, keyChange = cur.CredentialID, nil, "removed"
			if *f.apiKey != "" {
				newID, err := s.storeCredential(ctx, q, p, *f.apiKey)
				if err != nil {
					return err
				}
				credID, keyChange = &newID, "replaced"
			}
		}
		row, err := q.UpdateProvider(ctx, store.UpdateProviderParams{
			ID: id, Name: f.name, Type: f.typ, BaseUrl: f.baseURL, CredentialID: credID, TimeoutSeconds: f.timeout,
		})
		if err != nil {
			return err
		}
		if old != nil {
			// O texto cifrado antigo é apagado, não só revogado.
			if err := q.DeleteCredential(ctx, *old); err != nil {
				return err
			}
		}
		out = Provider(row)
		return audit(ctx, q, p, "provider.updated", "provider", id, "succeeded", map[string]any{"api_key": keyChange})
	})
	return out, err
}

func (s *Service) DeleteProvider(ctx context.Context, p tenancy.Principal, id uuid.UUID) error {
	return db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		credID, err := q.DeleteProvider(ctx, id)
		if err != nil {
			return inUse(notFound(err))
		}
		if credID != nil {
			if err := q.DeleteCredential(ctx, *credID); err != nil {
				return err
			}
		}
		return audit(ctx, q, p, "provider.deleted", "provider", id, "succeeded", nil)
	})
}

func (s *Service) storeCredential(ctx context.Context, q *store.Queries, p tenancy.Principal, apiKey string) (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, err
	}
	sealed, err := s.keys.Seal([]byte(apiKey), secrets.AAD(p.OrganizationID, id))
	if err != nil {
		return uuid.Nil, err
	}
	return id, q.InsertCredential(ctx, store.InsertCredentialParams{
		ID: id, OrganizationID: p.OrganizationID, OwnerUserID: p.UserID,
		KeyID: sealed.KeyID, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext,
	})
}

// TestProvider chama o provedor e grava o resultado. A API key é decifrada
// só para esta chamada e a decifragem fica na auditoria.
func (s *Service) TestProvider(ctx context.Context, p tenancy.Principal, id uuid.UUID) (gen.ProviderTestResult, error) {
	var (
		prov   Provider
		apiKey string
	)
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		var err error
		if prov, err = q.GetProvider(ctx, id); err != nil {
			return notFound(err)
		}
		if prov.CredentialID == nil {
			return nil
		}
		cred, err := q.GetActiveCredential(ctx, *prov.CredentialID)
		if err != nil {
			return fmt.Errorf("providers: credencial do provedor: %w", err)
		}
		plain, err := s.keys.Open(secrets.Sealed{KeyID: cred.KeyID, Nonce: cred.Nonce, Ciphertext: cred.Ciphertext},
			secrets.AAD(cred.OrganizationID, cred.ID))
		if err != nil {
			return fmt.Errorf("providers: decifrar credencial %s: %w", cred.ID, err)
		}
		apiKey = string(plain)
		return audit(ctx, q, p, "credential.decrypt", "credential", cred.ID, "succeeded",
			map[string]any{"purpose": "provider_test", "provider_id": prov.ID.String()})
	})
	if err != nil {
		return gen.ProviderTestResult{}, err
	}

	result := s.tester.test(ctx, prov.Type, prov.BaseUrl, apiKey, time.Duration(prov.TimeoutSeconds)*time.Second)
	raw, err := json.Marshal(result)
	if err != nil {
		return result, err
	}
	outcome, meta := "succeeded", map[string]any{"ok": result.Ok}
	if result.ErrorCode != nil {
		outcome, meta["error_code"] = "failed", string(*result.ErrorCode)
	}
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.SetProviderLastTest(ctx, store.SetProviderLastTestParams{ID: id, LastTest: raw}); err != nil {
			return err
		}
		return audit(ctx, q, p, "provider.tested", "provider", id, outcome, meta)
	})
	return result, err
}

// =============================================================== modelos

type modelFields struct {
	name, displayName string
	caps              []byte
	input, output     string
	enabled           bool
}

var decimalRe = regexp.MustCompile(`^\d{1,8}(\.\d{1,6})?$`)

func validateModel(in gen.ModelInput) (modelFields, error) {
	var v validator
	f := modelFields{name: strings.TrimSpace(in.Name), input: "0", output: "0", enabled: true}
	v.length("name", f.name, 1, 200)
	if in.DisplayName != nil {
		f.displayName = strings.TrimSpace(*in.DisplayName)
		v.length("display_name", f.displayName, 0, 200)
	}
	if in.Capabilities.ContextWindow < 1 {
		v.add("capabilities.context_window", "deve ser maior que zero")
	}
	if in.Capabilities.MaxOutputTokens < 1 {
		v.add("capabilities.max_output_tokens", "deve ser maior que zero")
	} else if in.Capabilities.ContextWindow >= 1 && in.Capabilities.MaxOutputTokens > in.Capabilities.ContextWindow {
		v.add("capabilities.max_output_tokens", "não pode passar da janela de contexto")
	}
	if pr := in.Pricing; pr != nil {
		f.input, f.output = pr.InputPerMillionUsd, pr.OutputPerMillionUsd
		if !decimalRe.MatchString(f.input) {
			v.add("pricing.input_per_million_usd", "use um decimal como 0.50 (até 6 casas)")
		}
		if !decimalRe.MatchString(f.output) {
			v.add("pricing.output_per_million_usd", "use um decimal como 0.50 (até 6 casas)")
		}
	}
	if in.Enabled != nil {
		f.enabled = *in.Enabled
	}
	caps, err := json.Marshal(in.Capabilities)
	if err != nil {
		return f, err
	}
	f.caps = caps
	return f, v.err()
}

func (s *Service) ListModels(ctx context.Context, p tenancy.Principal, providerID *uuid.UUID, page httpx.Page) ([]Model, *string, error) {
	var rows []store.ListModelsRow
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		rows, err = store.New(tx).ListModels(ctx, store.ListModelsParams{ProviderID: providerID, Before: page.Before, RowLimit: page.FetchLimit()})
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, next := httpx.Next(page, rows, func(r store.ListModelsRow) uuid.UUID { return r.ID })
	out := make([]Model, len(rows))
	for i, r := range rows {
		out[i] = Model(r)
	}
	return out, next, nil
}

func (s *Service) GetModel(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Model, error) {
	var out Model
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		out, err = store.New(tx).GetModel(ctx, id)
		return notFound(err)
	})
	return out, err
}

func (s *Service) CreateModel(ctx context.Context, p tenancy.Principal, in gen.ModelInput) (Model, error) {
	f, err := validateModel(in)
	if err != nil {
		return Model{}, err
	}
	var out Model
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		// A chave estrangeira só garante a mesma organização; o provedor
		// precisa ser visível a este usuário (RLS) para receber modelos.
		if _, err := q.GetProvider(ctx, in.ProviderId); errors.Is(err, pgx.ErrNoRows) {
			return &ValidationError{Fields: []httpx.FieldError{{Field: "provider_id", Message: "provedor não encontrado"}}}
		} else if err != nil {
			return err
		}
		row, err := q.InsertModel(ctx, store.InsertModelParams{
			OrganizationID: p.OrganizationID, OwnerUserID: p.UserID, ProviderID: in.ProviderId,
			Name: f.name, DisplayName: f.displayName, Capabilities: f.caps,
			InputPrice: f.input, OutputPrice: f.output, Enabled: f.enabled,
		})
		if err != nil {
			return duplicate(err)
		}
		out = Model(row)
		return audit(ctx, q, p, "model.created", "model", out.ID, "succeeded", nil)
	})
	return out, err
}

func (s *Service) UpdateModel(ctx context.Context, p tenancy.Principal, id uuid.UUID, in gen.ModelInput) (Model, error) {
	f, err := validateModel(in)
	if err != nil {
		return Model{}, err
	}
	var out Model
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		cur, err := q.GetModel(ctx, id)
		if err != nil {
			return notFound(err)
		}
		if cur.ProviderID != in.ProviderId {
			return &ValidationError{Fields: []httpx.FieldError{{Field: "provider_id", Message: "o provedor de um modelo não pode ser trocado"}}}
		}
		row, err := q.UpdateModel(ctx, store.UpdateModelParams{
			ID: id, Name: f.name, DisplayName: f.displayName, Capabilities: f.caps,
			InputPrice: f.input, OutputPrice: f.output, Enabled: f.enabled,
		})
		if err != nil {
			return duplicate(err)
		}
		out = Model(row)
		return audit(ctx, q, p, "model.updated", "model", id, "succeeded", nil)
	})
	return out, err
}

func (s *Service) DeleteModel(ctx context.Context, p tenancy.Principal, id uuid.UUID) error {
	return db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		n, err := q.DeleteModel(ctx, id)
		if err != nil {
			return inUse(err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit(ctx, q, p, "model.deleted", "model", id, "succeeded", nil)
	})
}

// ============================================================== helpers

type validator struct{ fields []httpx.FieldError }

func (v *validator) add(field, msg string) {
	v.fields = append(v.fields, httpx.FieldError{Field: field, Message: msg})
}

func (v *validator) length(field, s string, min, max int) {
	if n := utf8.RuneCountInString(s); n < min || n > max {
		v.add(field, fmt.Sprintf("deve ter entre %d e %d caracteres", min, max))
	}
}

func (v *validator) err() error {
	if len(v.fields) == 0 {
		return nil
	}
	return &ValidationError{Fields: v.fields}
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func inUse(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return ErrInUse
	}
	return err
}

func duplicate(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrModelExists
	}
	return err
}

func audit(ctx context.Context, q *store.Queries, p tenancy.Principal, action, resourceType string, resourceID uuid.UUID, outcome string, meta map[string]any) error {
	if meta == nil {
		meta = map[string]any{}
	}
	if ip := httpx.MetaFromContext(ctx).ClientIP; ip != "" {
		meta["ip"] = ip
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	user, rid := p.UserID, resourceID.String()
	return q.InsertAuditLog(ctx, store.InsertAuditLogParams{
		OrganizationID: p.OrganizationID,
		ActorUserID:    &user,
		ActorType:      "user",
		Action:         action,
		ResourceType:   resourceType,
		ResourceID:     &rid,
		Outcome:        outcome,
		Metadata:       raw,
	})
}
