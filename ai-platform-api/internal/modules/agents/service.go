// Package agents cadastra agentes: o rascunho editável, as versões
// publicadas (imutáveis, executadas pelo engine), o ciclo de vida e as
// ferramentas permitidas.
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

var (
	ErrNotFound          = errors.New("agents: não encontrado")
	ErrStaleRevision     = errors.New("agents: rascunho alterado por outra gravação")
	ErrArchived          = errors.New("agents: agente arquivado")
	ErrNotPublished      = errors.New("agents: agente sem versão publicada")
	ErrInvalidTransition = errors.New("agents: mudança de status não permitida")
	ErrPublished         = errors.New("agents: agente já publicado")
	ErrNoChanges         = errors.New("agents: nada novo para publicar")
	ErrModelUnavailable  = errors.New("agents: modelo indisponível")
)

// ValidationError lista os campos inválidos de uma requisição.
type ValidationError struct{ Fields []httpx.FieldError }

func (e *ValidationError) Error() string { return "agents: dados inválidos" }

type Service struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

func NewService(pool *pgxpool.Pool, log *slog.Logger) *Service { return &Service{pool: pool, log: log} }

// Agent é o rascunho com o número e a revisão da versão publicada atual.
type Agent = store.GetAgentRow

// Version é uma versão publicada.
type Version = store.InsertAgentVersionRow

// ============================================================ validação

type draft struct {
	workspaceID        uuid.UUID
	name, description  string
	avatarURL          *string
	role, personality  string
	instructions       string
	objectives         []byte
	modelID            uuid.UUID
	fallbackID         *uuid.UUID
	autonomy           store.AutonomyLevel
	generation, limits []byte
	maxOutputTokens    *int
}

var decimalRe = regexp.MustCompile(`^\d{1,8}(\.\d{1,6})?$`)

func validateDraft(in gen.AgentInput) (draft, error) {
	var v validator
	d := draft{
		workspaceID:  in.WorkspaceId,
		name:         strings.TrimSpace(in.Name),
		description:  strings.TrimSpace(deref(in.Description)),
		role:         strings.TrimSpace(deref(in.Role)),
		personality:  strings.TrimSpace(deref(in.Personality)),
		instructions: strings.TrimSpace(in.Instructions),
		modelID:      in.ModelId,
		fallbackID:   in.FallbackModelId,
		autonomy:     store.AutonomyLevelAssistant,
	}
	v.length("name", d.name, 1, 120)
	v.length("description", d.description, 0, 2000)
	v.length("role", d.role, 0, 120)
	v.length("personality", d.personality, 0, 4000)
	v.length("instructions", d.instructions, 1, 32000)

	if in.AvatarUrl != nil && strings.TrimSpace(*in.AvatarUrl) != "" {
		u, err := url.Parse(strings.TrimSpace(*in.AvatarUrl))
		if err != nil || u.Scheme != "https" || u.Host == "" || len(*in.AvatarUrl) > 2048 {
			v.add("avatar_url", "use uma URL https")
		} else {
			s := u.String()
			d.avatarURL = &s
		}
	}

	objectives := []string{}
	if in.Objectives != nil {
		if len(*in.Objectives) > 20 {
			v.add("objectives", "no máximo 20 objetivos")
		}
		for i, o := range *in.Objectives {
			o = strings.TrimSpace(o)
			if o == "" {
				continue
			}
			if utf8.RuneCountInString(o) > 500 {
				v.add(fmt.Sprintf("objectives[%d]", i), "no máximo 500 caracteres")
			}
			objectives = append(objectives, o)
		}
	}
	d.objectives, _ = json.Marshal(objectives)

	if in.AutonomyLevel != nil {
		switch *in.AutonomyLevel {
		case gen.AutonomyLevelAssistant, gen.AutonomyLevelAssisted:
			d.autonomy = store.AutonomyLevel(*in.AutonomyLevel)
		case gen.AutonomyLevelControlledAutonomous, gen.AutonomyLevelProactive:
			v.add("autonomy_level", "disponível só depois do Approval Center; use assistant ou assisted")
		default:
			v.add("autonomy_level", "valor inválido")
		}
	}
	if d.fallbackID != nil && *d.fallbackID == d.modelID {
		v.add("fallback_model_id", "o modelo reserva precisa ser diferente do principal")
	}

	genParams := gen.GenerationParams{}
	if g := in.Generation; g != nil {
		genParams = *g
		if g.Temperature != nil && (*g.Temperature < 0 || *g.Temperature > 2) {
			v.add("generation.temperature", "deve estar entre 0 e 2")
		}
		if g.TopP != nil && (*g.TopP < 0 || *g.TopP > 1) {
			v.add("generation.top_p", "deve estar entre 0 e 1")
		}
		if g.MaxOutputTokens != nil && *g.MaxOutputTokens < 1 {
			v.add("generation.max_output_tokens", "deve ser maior que zero")
		}
		d.maxOutputTokens = g.MaxOutputTokens
	}
	d.generation, _ = json.Marshal(genParams)

	limits := gen.AgentLimits{}
	if l := in.Limits; l != nil {
		limits = *l
		rangeCheck(&v, "limits.max_iterations", l.MaxIterations, 1, 50)
		rangeCheck(&v, "limits.max_tool_calls", l.MaxToolCalls, 0, 100)
		rangeCheck(&v, "limits.max_total_tokens", l.MaxTotalTokens, 1000, 10_000_000)
		rangeCheck(&v, "limits.timeout_seconds", l.TimeoutSeconds, 10, 3600)
		if l.MaxCostUsd != nil && !decimalRe.MatchString(*l.MaxCostUsd) {
			v.add("limits.max_cost_usd", "use um decimal como 0.50 (até 6 casas)")
		}
	}
	d.limits, _ = json.Marshal(limits)
	return d, v.err()
}

// checkRefs confere workspace e modelos sob RLS: a chave estrangeira só
// garante a mesma organização, não que o modelo seja deste usuário.
func checkRefs(ctx context.Context, q *store.Queries, p tenancy.Principal, d draft) error {
	var v validator
	if _, err := q.GetWorkspace(ctx, store.GetWorkspaceParams{OrganizationID: p.OrganizationID, ID: d.workspaceID}); errors.Is(err, pgx.ErrNoRows) {
		v.add("workspace_id", "workspace não encontrado")
	} else if err != nil {
		return err
	}
	model, err := q.GetModel(ctx, d.modelID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		v.add("model_id", "modelo não encontrado")
	case err != nil:
		return err
	case d.maxOutputTokens != nil:
		var caps gen.ModelCapabilities
		if json.Unmarshal(model.Capabilities, &caps) == nil && *d.maxOutputTokens > caps.MaxOutputTokens {
			v.add("generation.max_output_tokens", fmt.Sprintf("o modelo aceita no máximo %d", caps.MaxOutputTokens))
		}
	}
	if d.fallbackID != nil {
		if _, err := q.GetModel(ctx, *d.fallbackID); errors.Is(err, pgx.ErrNoRows) {
			v.add("fallback_model_id", "modelo não encontrado")
		} else if err != nil {
			return err
		}
	}
	return v.err()
}

// ============================================================== leitura

func (s *Service) List(ctx context.Context, p tenancy.Principal, status *gen.AgentStatus, workspace *uuid.UUID, page httpx.Page) ([]Agent, *string, error) {
	var rows []store.ListAgentsRow
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		rows, err = store.New(tx).ListAgents(ctx, store.ListAgentsParams{
			Status: (*store.AgentStatus)(status), WorkspaceID: workspace, Before: page.Before, RowLimit: page.FetchLimit(),
		})
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, next := httpx.Next(page, rows, func(r store.ListAgentsRow) uuid.UUID { return r.ID })
	out := make([]Agent, len(rows))
	for i, r := range rows {
		out[i] = Agent(r)
	}
	return out, next, nil
}

func (s *Service) Get(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Agent, error) {
	var out Agent
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		out, err = store.New(tx).GetAgent(ctx, id)
		return notFound(err)
	})
	return out, err
}

func (s *Service) Tools(ctx context.Context, p tenancy.Principal, id uuid.UUID) ([]EnabledTool, int, error) {
	var (
		tools []EnabledTool
		rev   int
	)
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		a, err := q.GetAgent(ctx, id)
		if err != nil {
			return notFound(err)
		}
		rev = int(a.DraftRevision)
		tools, err = loadTools(ctx, q, id)
		return err
	})
	return tools, rev, err
}

func (s *Service) Versions(ctx context.Context, p tenancy.Principal, id uuid.UUID, page httpx.Page) ([]Version, *string, error) {
	var rows []store.ListAgentVersionsRow
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if _, err := q.GetAgent(ctx, id); err != nil {
			return notFound(err)
		}
		var err error
		rows, err = q.ListAgentVersions(ctx, store.ListAgentVersionsParams{AgentID: id, Before: page.Before, RowLimit: page.FetchLimit()})
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, next := httpx.Next(page, rows, func(r store.ListAgentVersionsRow) uuid.UUID { return r.ID })
	out := make([]Version, len(rows))
	for i, r := range rows {
		out[i] = Version(r)
	}
	return out, next, nil
}

// ============================================================= rascunho

func (s *Service) Create(ctx context.Context, p tenancy.Principal, in gen.AgentInput) (Agent, error) {
	d, err := validateDraft(in)
	if err != nil {
		return Agent{}, err
	}
	var out Agent
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := checkRefs(ctx, q, p, d); err != nil {
			return err
		}
		id, err := q.InsertAgent(ctx, store.InsertAgentParams{
			OrganizationID: p.OrganizationID, OwnerUserID: p.UserID, WorkspaceID: d.workspaceID,
			Name: d.name, Description: d.description, AvatarUrl: d.avatarURL, Role: d.role,
			Personality: d.personality, Instructions: d.instructions, Objectives: d.objectives,
			ModelID: d.modelID, FallbackModelID: d.fallbackID, AutonomyLevel: d.autonomy,
			Generation: d.generation, Limits: d.limits,
		})
		if err != nil {
			return err
		}
		if err := saveTools(ctx, q, p, id, DefaultTools()); err != nil {
			return err
		}
		if err := audit(ctx, q, p, "agent.created", id, nil); err != nil {
			return err
		}
		out, err = q.GetAgent(ctx, id)
		return err
	})
	return out, err
}

func (s *Service) Update(ctx context.Context, p tenancy.Principal, id uuid.UUID, expected *int, in gen.AgentInput) (Agent, error) {
	d, err := validateDraft(in)
	if err != nil {
		return Agent{}, err
	}
	var out Agent
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if _, err := lockEditable(ctx, q, id, expected); err != nil {
			return err
		}
		if err := checkRefs(ctx, q, p, d); err != nil {
			return err
		}
		if err := q.UpdateAgentDraft(ctx, store.UpdateAgentDraftParams{
			ID: id, WorkspaceID: d.workspaceID, Name: d.name, Description: d.description,
			AvatarUrl: d.avatarURL, Role: d.role, Personality: d.personality, Instructions: d.instructions,
			Objectives: d.objectives, ModelID: d.modelID, FallbackModelID: d.fallbackID,
			AutonomyLevel: d.autonomy, Generation: d.generation, Limits: d.limits,
		}); err != nil {
			return err
		}
		if err := audit(ctx, q, p, "agent.updated", id, nil); err != nil {
			return err
		}
		out, err = q.GetAgent(ctx, id)
		return err
	})
	return out, err
}

func (s *Service) SetTools(ctx context.Context, p tenancy.Principal, id uuid.UUID, expected *int, in []gen.AgentTool) ([]EnabledTool, int, error) {
	tools, err := ValidateTools(in)
	if err != nil {
		return nil, 0, err
	}
	var rev int
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		lock, err := lockEditable(ctx, q, id, expected)
		if err != nil {
			return err
		}
		if err := q.DeleteAgentTools(ctx, id); err != nil {
			return err
		}
		if err := saveTools(ctx, q, p, id, tools); err != nil {
			return err
		}
		if err := q.BumpAgentRevision(ctx, id); err != nil {
			return err
		}
		rev = int(lock.DraftRevision) + 1
		names := make([]string, len(tools))
		for i, t := range tools {
			names[i] = t.Name
		}
		return audit(ctx, q, p, "agent.tools_updated", id, map[string]any{"tools": names})
	})
	return tools, rev, err
}

// lockEditable trava o agente e confere se o rascunho pode ser gravado.
func lockEditable(ctx context.Context, q *store.Queries, id uuid.UUID, expected *int) (store.LockAgentRow, error) {
	lock, err := q.LockAgent(ctx, id)
	if err != nil {
		return lock, notFound(err)
	}
	if lock.Status == store.AgentStatusArchived {
		return lock, ErrArchived
	}
	if expected != nil && *expected != int(lock.DraftRevision) {
		return lock, ErrStaleRevision
	}
	return lock, nil
}

// =========================================================== publicação

func (s *Service) Publish(ctx context.Context, p tenancy.Principal, id uuid.UUID, notes string) (Version, error) {
	notes = strings.TrimSpace(notes)
	if utf8.RuneCountInString(notes) > 2000 {
		return Version{}, &ValidationError{Fields: []httpx.FieldError{{Field: "notes", Message: "no máximo 2000 caracteres"}}}
	}
	var out Version
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if _, err := lockEditable(ctx, q, id, nil); err != nil {
			return err
		}
		a, err := q.GetAgent(ctx, id)
		if err != nil {
			return err
		}
		if a.PublishedRevision != nil && *a.PublishedRevision == a.DraftRevision {
			return ErrNoChanges
		}
		model, err := usableModel(ctx, q, a.ModelID)
		if err != nil {
			return err
		}
		var fallback *SnapshotModel
		if a.FallbackModelID != nil {
			fb, err := usableModel(ctx, q, *a.FallbackModelID)
			if err != nil {
				return err
			}
			fallback = &fb
		}
		tools, err := loadTools(ctx, q, id)
		if err != nil {
			return err
		}
		version, err := q.NextAgentVersion(ctx, id)
		if err != nil {
			return err
		}
		snap, err := BuildSnapshot(a, int(version), model, fallback, tools)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			return err
		}
		out, err = q.InsertAgentVersion(ctx, store.InsertAgentVersionParams{
			OrganizationID: p.OrganizationID, OwnerUserID: p.UserID, AgentID: id, Version: version,
			Snapshot: raw, Notes: notes, ModelID: a.ModelID, FallbackModelID: a.FallbackModelID,
			DraftRevision: a.DraftRevision,
		})
		if err != nil {
			return err
		}
		if err := q.SetAgentCurrentVersion(ctx, store.SetAgentCurrentVersionParams{ID: id, VersionID: &out.ID}); err != nil {
			return err
		}
		return audit(ctx, q, p, "agent.published", id, map[string]any{"version": version})
	})
	return out, err
}

func usableModel(ctx context.Context, q *store.Queries, id uuid.UUID) (SnapshotModel, error) {
	m, err := q.GetModel(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !m.Enabled) {
		return SnapshotModel{}, ErrModelUnavailable
	}
	if err != nil {
		return SnapshotModel{}, err
	}
	return snapshotModel(m)
}

// ========================================================= ciclo de vida

func (s *Service) Activate(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Agent, error) {
	return s.transition(ctx, p, id, "agent.activated", func(l store.LockAgentRow) (store.AgentStatus, error) {
		switch {
		case l.Status == store.AgentStatusArchived:
			return "", ErrInvalidTransition
		case l.CurrentVersionID == nil:
			return "", ErrNotPublished
		}
		return store.AgentStatusActive, nil
	})
}

func (s *Service) Pause(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Agent, error) {
	return s.transition(ctx, p, id, "agent.paused", func(l store.LockAgentRow) (store.AgentStatus, error) {
		if l.Status != store.AgentStatusActive && l.Status != store.AgentStatusPaused {
			return "", ErrInvalidTransition
		}
		return store.AgentStatusPaused, nil
	})
}

func (s *Service) Archive(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Agent, error) {
	return s.transition(ctx, p, id, "agent.archived", func(store.LockAgentRow) (store.AgentStatus, error) {
		return store.AgentStatusArchived, nil
	})
}

// transition aplica uma mudança de status; repetir a mesma é idempotente.
func (s *Service) transition(ctx context.Context, p tenancy.Principal, id uuid.UUID, action string,
	next func(store.LockAgentRow) (store.AgentStatus, error)) (Agent, error) {
	var out Agent
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		lock, err := q.LockAgent(ctx, id)
		if err != nil {
			return notFound(err)
		}
		to, err := next(lock)
		if err != nil {
			return err
		}
		if to != lock.Status {
			if err := q.SetAgentStatus(ctx, store.SetAgentStatusParams{ID: id, Status: to}); err != nil {
				return err
			}
			if err := audit(ctx, q, p, action, id, map[string]any{"from": lock.Status, "to": to}); err != nil {
				return err
			}
		}
		out, err = q.GetAgent(ctx, id)
		return err
	})
	return out, err
}

func (s *Service) Delete(ctx context.Context, p tenancy.Principal, id uuid.UUID) error {
	return db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		lock, err := q.LockAgent(ctx, id)
		if err != nil {
			return notFound(err)
		}
		if lock.CurrentVersionID != nil {
			return ErrPublished
		}
		if err := q.DeleteAgent(ctx, id); err != nil {
			return err
		}
		return audit(ctx, q, p, "agent.deleted", id, nil)
	})
}

func (s *Service) Duplicate(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Agent, error) {
	var out Agent
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		src, err := q.GetAgent(ctx, id)
		if err != nil {
			return notFound(err)
		}
		tools, err := loadTools(ctx, q, id)
		if err != nil {
			return err
		}
		newID, err := q.InsertAgent(ctx, store.InsertAgentParams{
			OrganizationID: p.OrganizationID, OwnerUserID: p.UserID, WorkspaceID: src.WorkspaceID,
			Name: truncate("Cópia de "+src.Name, 120), Description: src.Description, AvatarUrl: src.AvatarUrl,
			Role: src.Role, Personality: src.Personality, Instructions: src.Instructions,
			Objectives: src.Objectives, ModelID: src.ModelID, FallbackModelID: src.FallbackModelID,
			AutonomyLevel: src.AutonomyLevel, Generation: src.Generation, Limits: src.Limits,
		})
		if err != nil {
			return err
		}
		if err := saveTools(ctx, q, p, newID, tools); err != nil {
			return err
		}
		if err := audit(ctx, q, p, "agent.duplicated", newID, map[string]any{"source_agent_id": id.String()}); err != nil {
			return err
		}
		out, err = q.GetAgent(ctx, newID)
		return err
	})
	return out, err
}

// ============================================================== helpers

func loadTools(ctx context.Context, q *store.Queries, agentID uuid.UUID) ([]EnabledTool, error) {
	rows, err := q.ListAgentTools(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]EnabledTool, len(rows))
	for i, r := range rows {
		cfg := map[string]any{}
		if err := json.Unmarshal(r.Config, &cfg); err != nil {
			return nil, err
		}
		out[i] = EnabledTool{Name: r.ToolName, Config: cfg}
	}
	return out, nil
}

func saveTools(ctx context.Context, q *store.Queries, p tenancy.Principal, agentID uuid.UUID, tools []EnabledTool) error {
	for _, t := range tools {
		cfg, err := json.Marshal(t.Config)
		if err != nil {
			return err
		}
		if err := q.InsertAgentTool(ctx, store.InsertAgentToolParams{
			OrganizationID: p.OrganizationID, OwnerUserID: p.UserID, AgentID: agentID, ToolName: t.Name, Config: cfg,
		}); err != nil {
			return err
		}
	}
	return nil
}

type validator struct{ fields []httpx.FieldError }

func (v *validator) add(field, msg string) {
	v.fields = append(v.fields, httpx.FieldError{Field: field, Message: msg})
}

func (v *validator) length(field, s string, min, max int) {
	if n := utf8.RuneCountInString(s); n < min || n > max {
		if min == 0 {
			v.add(field, fmt.Sprintf("no máximo %d caracteres", max))
		} else {
			v.add(field, fmt.Sprintf("deve ter entre %d e %d caracteres", min, max))
		}
	}
}

func (v *validator) err() error {
	if len(v.fields) == 0 {
		return nil
	}
	return &ValidationError{Fields: v.fields}
}

func rangeCheck(v *validator, field string, val *int, min, max int) {
	if val != nil && (*val < min || *val > max) {
		v.add(field, fmt.Sprintf("deve estar entre %d e %d", min, max))
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func truncate(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func audit(ctx context.Context, q *store.Queries, p tenancy.Principal, action string, agentID uuid.UUID, meta map[string]any) error {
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
	user, rid := p.UserID, agentID.String()
	return q.InsertAuditLog(ctx, store.InsertAuditLogParams{
		OrganizationID: p.OrganizationID, ActorUserID: &user, ActorType: "user", Action: action,
		ResourceType: "agent", ResourceID: &rid, Outcome: "succeeded", Metadata: raw,
	})
}
