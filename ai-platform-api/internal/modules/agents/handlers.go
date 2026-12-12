package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/api/problem"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

// Handlers implementa as operações de agentes e do catálogo de ferramentas.
type Handlers struct{ svc *Service }

func NewHandlers(svc *Service) *Handlers { return &Handlers{svc: svc} }

var (
	errAgentNotFound = problem.NotFound("agent_not_found")
	staleRevision    = problem.Conflict("stale_revision", "O agente foi alterado em outra aba ou sessão. Recarregue para ver a versão atual.")
	archivedConflict = problem.Conflict("agent_archived", "Agentes arquivados não podem ser alterados.")
)

func (h *Handlers) ListAgents(ctx context.Context, req gen.ListAgentsRequestObject) (gen.ListAgentsResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, prob := problem.Page(req.Params.Limit, req.Params.Cursor)
	if prob != nil {
		return gen.ListAgentsdefaultApplicationProblemPlusJSONResponse{Body: *prob, StatusCode: prob.Status}, nil
	}
	rows, next, err := h.svc.List(ctx, p, req.Params.Status, req.Params.WorkspaceId, page)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Agent, len(rows))
	for i, r := range rows {
		if items[i], err = agent(r); err != nil {
			return nil, err
		}
	}
	return gen.ListAgents200JSONResponse{Items: items, NextCursor: next}, nil
}

func (h *Handlers) CreateAgent(ctx context.Context, req gen.CreateAgentRequestObject) (gen.CreateAgentResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	a, err := h.svc.Create(ctx, p, *req.Body)
	var verr *ValidationError
	switch {
	case err == nil:
		out, err := agent(a)
		return gen.CreateAgent201JSONResponse(out), err
	case errors.As(err, &verr):
		return gen.CreateAgent400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.Validation(verr.Fields))}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) GetAgent(ctx context.Context, req gen.GetAgentRequestObject) (gen.GetAgentResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	a, err := h.svc.Get(ctx, p, req.Id)
	switch {
	case err == nil:
		out, err := agent(a)
		return gen.GetAgent200JSONResponse(out), err
	case errors.Is(err, ErrNotFound):
		return gen.GetAgent404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) UpdateAgent(ctx context.Context, req gen.UpdateAgentRequestObject) (gen.UpdateAgentResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	expected, ok := parseRevision(req.Params.IfMatch)
	if !ok {
		return gen.UpdateAgent400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(badIfMatch())}, nil
	}
	a, err := h.svc.Update(ctx, p, req.Id, expected, *req.Body)
	var verr *ValidationError
	switch {
	case err == nil:
		out, err := agent(a)
		return gen.UpdateAgent200JSONResponse(out), err
	case errors.As(err, &verr):
		return gen.UpdateAgent400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.Validation(verr.Fields))}, nil
	case errors.Is(err, ErrNotFound):
		return gen.UpdateAgent404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	case errors.Is(err, ErrStaleRevision):
		return gen.UpdateAgent409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: staleRevision}, nil
	case errors.Is(err, ErrArchived):
		return gen.UpdateAgent409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: archivedConflict}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) DeleteAgent(ctx context.Context, req gen.DeleteAgentRequestObject) (gen.DeleteAgentResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	err = h.svc.Delete(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.DeleteAgent204Response{}, nil
	case errors.Is(err, ErrNotFound):
		return gen.DeleteAgent404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	case errors.Is(err, ErrPublished):
		return gen.DeleteAgent409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: problem.Conflict(
			"agent_published", "Agentes com versão publicada não podem ser excluídos; arquive o agente.")}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) ActivateAgent(ctx context.Context, req gen.ActivateAgentRequestObject) (gen.ActivateAgentResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	a, err := h.svc.Activate(ctx, p, req.Id)
	if conflict, ok := lifecycleConflict(err); ok {
		return gen.ActivateAgent409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict}, nil
	}
	switch {
	case err == nil:
		out, err := agent(a)
		return gen.ActivateAgent200JSONResponse(out), err
	case errors.Is(err, ErrNotFound):
		return gen.ActivateAgent404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) PauseAgent(ctx context.Context, req gen.PauseAgentRequestObject) (gen.PauseAgentResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	a, err := h.svc.Pause(ctx, p, req.Id)
	if conflict, ok := lifecycleConflict(err); ok {
		return gen.PauseAgent409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict}, nil
	}
	switch {
	case err == nil:
		out, err := agent(a)
		return gen.PauseAgent200JSONResponse(out), err
	case errors.Is(err, ErrNotFound):
		return gen.PauseAgent404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) ArchiveAgent(ctx context.Context, req gen.ArchiveAgentRequestObject) (gen.ArchiveAgentResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	a, err := h.svc.Archive(ctx, p, req.Id)
	switch {
	case err == nil:
		out, err := agent(a)
		return gen.ArchiveAgent200JSONResponse(out), err
	case errors.Is(err, ErrNotFound):
		return gen.ArchiveAgent404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) DuplicateAgent(ctx context.Context, req gen.DuplicateAgentRequestObject) (gen.DuplicateAgentResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	a, err := h.svc.Duplicate(ctx, p, req.Id)
	switch {
	case err == nil:
		out, err := agent(a)
		return gen.DuplicateAgent201JSONResponse(out), err
	case errors.Is(err, ErrNotFound):
		return gen.DuplicateAgent404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) PublishAgent(ctx context.Context, req gen.PublishAgentRequestObject) (gen.PublishAgentResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	notes := ""
	if req.Body != nil && req.Body.Notes != nil {
		notes = *req.Body.Notes
	}
	v, err := h.svc.Publish(ctx, p, req.Id, notes)
	var verr *ValidationError
	switch {
	case err == nil:
		out, err := version(v)
		return gen.PublishAgent201JSONResponse(out), err
	case errors.As(err, &verr):
		return gen.PublishAgent400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.Validation(verr.Fields))}, nil
	case errors.Is(err, ErrModelUnavailable):
		return gen.PublishAgent400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.New(
			http.StatusBadRequest, "model_unavailable", "O modelo principal ou o reserva está desativado ou foi removido."))}, nil
	case errors.Is(err, ErrNotFound):
		return gen.PublishAgent404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	case errors.Is(err, ErrArchived):
		return gen.PublishAgent409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: archivedConflict}, nil
	case errors.Is(err, ErrNoChanges):
		return gen.PublishAgent409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: problem.Conflict(
			"no_unpublished_changes", "O rascunho é igual à versão publicada.")}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) ListAgentVersions(ctx context.Context, req gen.ListAgentVersionsRequestObject) (gen.ListAgentVersionsResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, prob := problem.Page(req.Params.Limit, req.Params.Cursor)
	if prob != nil {
		return gen.ListAgentVersionsdefaultApplicationProblemPlusJSONResponse{Body: *prob, StatusCode: prob.Status}, nil
	}
	rows, next, err := h.svc.Versions(ctx, p, req.Id, page)
	if errors.Is(err, ErrNotFound) {
		return gen.ListAgentVersions404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	}
	if err != nil {
		return nil, err
	}
	items := make([]gen.AgentVersion, len(rows))
	for i, r := range rows {
		if items[i], err = version(r); err != nil {
			return nil, err
		}
	}
	return gen.ListAgentVersions200JSONResponse{Items: items, NextCursor: next}, nil
}

func (h *Handlers) GetAgentTools(ctx context.Context, req gen.GetAgentToolsRequestObject) (gen.GetAgentToolsResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	tools, rev, err := h.svc.Tools(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.GetAgentTools200JSONResponse(agentTools(tools, rev)), nil
	case errors.Is(err, ErrNotFound):
		return gen.GetAgentTools404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) SetAgentTools(ctx context.Context, req gen.SetAgentToolsRequestObject) (gen.SetAgentToolsResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	expected, ok := parseRevision(req.Params.IfMatch)
	if !ok {
		return gen.SetAgentTools400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(badIfMatch())}, nil
	}
	tools, rev, err := h.svc.SetTools(ctx, p, req.Id, expected, req.Body.Tools)
	var verr *ValidationError
	switch {
	case err == nil:
		return gen.SetAgentTools200JSONResponse(agentTools(tools, rev)), nil
	case errors.As(err, &verr):
		return gen.SetAgentTools400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.Validation(verr.Fields))}, nil
	case errors.Is(err, ErrToolRiskNotAllowed):
		return gen.SetAgentTools403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(problem.New(
			http.StatusForbidden, "tool_risk_not_allowed", "Ferramentas que alteram dados externos exigem aprovação humana, ainda indisponível."))}, nil
	case errors.Is(err, ErrNotFound):
		return gen.SetAgentTools404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errAgentNotFound}, nil
	case errors.Is(err, ErrStaleRevision):
		return gen.SetAgentTools409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: staleRevision}, nil
	case errors.Is(err, ErrArchived):
		return gen.SetAgentTools409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: archivedConflict}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) ListTools(context.Context, gen.ListToolsRequestObject) (gen.ListToolsResponseObject, error) {
	specs := Catalog()
	items := make([]gen.Tool, len(specs))
	for i, t := range specs {
		items[i] = gen.Tool{
			Name: t.Name, Version: t.Version, Description: t.Description, Risk: t.Risk,
			Idempotent: t.Idempotent, InputSchema: t.InputSchema, Available: allowedRisks[t.Risk],
		}
	}
	return gen.ListTools200JSONResponse{Items: items}, nil
}

// ---------------------------------------------------------- conversões

func agent(a Agent) (gen.Agent, error) {
	d, err := decodeDraft(a)
	if err != nil {
		return gen.Agent{}, err
	}
	out := gen.Agent{
		Id: a.ID, WorkspaceId: a.WorkspaceID, Name: a.Name, Instructions: a.Instructions,
		Description: &a.Description, Role: &a.Role, Personality: &a.Personality, AvatarUrl: a.AvatarUrl,
		Objectives: &d.objectives, ModelId: a.ModelID, FallbackModelId: a.FallbackModelID,
		AutonomyLevel: gen.AutonomyLevel(a.AutonomyLevel), Generation: &d.generation, Limits: &d.limits,
		Status: gen.AgentStatus(a.Status), DraftRevision: int(a.DraftRevision),
		HasUnpublishedChanges: a.PublishedRevision == nil || *a.PublishedRevision != a.DraftRevision,
		CreatedAt:             a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
	if a.PublishedVersion != nil {
		v := int(*a.PublishedVersion)
		out.PublishedVersion = &v
	}
	return out, nil
}

func version(v Version) (gen.AgentVersion, error) {
	var snap map[string]any
	if err := json.Unmarshal(v.Snapshot, &snap); err != nil {
		return gen.AgentVersion{}, err
	}
	out := gen.AgentVersion{Id: v.ID, AgentId: v.AgentID, Version: int(v.Version), Snapshot: snap, PublishedAt: v.PublishedAt}
	if v.Notes != "" {
		out.Notes = &v.Notes
	}
	return out, nil
}

func agentTools(tools []EnabledTool, rev int) gen.AgentTools {
	out := gen.AgentTools{Tools: make([]gen.AgentTool, len(tools)), DraftRevision: &rev}
	for i, t := range tools {
		cfg := t.Config
		out.Tools[i] = gen.AgentTool{Name: t.Name, Config: &cfg}
	}
	return out
}

func lifecycleConflict(err error) (gen.ConflictApplicationProblemPlusJSONResponse, bool) {
	switch {
	case errors.Is(err, ErrNotPublished):
		return problem.Conflict("agent_not_published", "Publique uma versão antes de ativar o agente."), true
	case errors.Is(err, ErrInvalidTransition):
		return problem.Conflict("invalid_transition", "Esta mudança de status não é permitida."), true
	}
	return gen.ConflictApplicationProblemPlusJSONResponse{}, false
}

// parseRevision lê If-Match: 3, "3" ou W/"3". Ausente: sem checagem.
func parseRevision(h *gen.DraftRevision) (*int, bool) {
	if h == nil || strings.TrimSpace(*h) == "" {
		return nil, true
	}
	s := strings.Trim(strings.TrimPrefix(strings.TrimSpace(*h), "W/"), `"`)
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return nil, false
	}
	return &n, true
}

func badIfMatch() gen.Problem {
	return problem.Validation([]httpx.FieldError{{Field: "If-Match", Message: "use a draft_revision do agente"}})
}
