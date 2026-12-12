package tasks

import (
	"context"
	"errors"
	"net/http"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/api/problem"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/runs"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

type Handlers struct{ svc *Service }

func NewHandlers(svc *Service) *Handlers { return &Handlers{svc: svc} }

var (
	errTaskNotFound  = problem.NotFound("task_not_found")
	agentNotActive   = problem.Conflict("agent_not_active", "O agente precisa estar ativo, com uma versão publicada.")
	noActiveRun      = problem.Conflict("no_active_run", "A tarefa não está em execução.")
	idempotencyReuse = problem.Conflict("idempotency_key_reused", "Esta Idempotency-Key já foi usada em outro pedido.")
)

func (h *Handlers) ListTasks(ctx context.Context, req gen.ListTasksRequestObject) (gen.ListTasksResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, prob := problem.Page(req.Params.Limit, req.Params.Cursor)
	if prob != nil {
		return gen.ListTasksdefaultApplicationProblemPlusJSONResponse{Body: *prob, StatusCode: prob.Status}, nil
	}
	rows, next, err := h.svc.List(ctx, p, req.Params.AgentId, req.Params.Status, page)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Task, len(rows))
	for i, r := range rows {
		items[i] = task(Task{GetTaskRow: store.GetTaskRow(r)})
	}
	return gen.ListTasks200JSONResponse{Items: items, NextCursor: next}, nil
}

func (h *Handlers) CreateTask(ctx context.Context, req gen.CreateTaskRequestObject) (gen.CreateTaskResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	t, err := h.svc.Create(ctx, p, *req.Body, req.Params.IdempotencyKey)
	var verr *ValidationError
	switch {
	case err == nil:
		return gen.CreateTask202JSONResponse(task(t)), nil
	case errors.As(err, &verr):
		return gen.CreateTask400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.Validation(verr.Fields))}, nil
	case errors.Is(err, ErrAgentNotFound):
		// O agente pode ser de outro usuário: mesma resposta de inexistente.
		return gen.CreateTask400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(
			problem.New(http.StatusBadRequest, "agent_not_found", "Agente não encontrado."))}, nil
	case errors.Is(err, ErrAgentNotActive):
		return gen.CreateTask409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: agentNotActive}, nil
	case errors.Is(err, ErrIdempotencyReuse):
		return gen.CreateTask409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: idempotencyReuse}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) GetTask(ctx context.Context, req gen.GetTaskRequestObject) (gen.GetTaskResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	t, err := h.svc.Get(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.GetTask200JSONResponse(task(t)), nil
	case errors.Is(err, ErrNotFound):
		return gen.GetTask404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errTaskNotFound}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) CancelTask(ctx context.Context, req gen.CancelTaskRequestObject) (gen.CancelTaskResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	t, err := h.svc.Cancel(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.CancelTask202JSONResponse(task(t)), nil
	case errors.Is(err, ErrNotFound):
		return gen.CancelTask404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errTaskNotFound}, nil
	case errors.Is(err, ErrNoActiveRun):
		return gen.CancelTask409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: noActiveRun}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) ListTaskExecutions(ctx context.Context, req gen.ListTaskExecutionsRequestObject) (gen.ListTaskExecutionsResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, prob := problem.Page(req.Params.Limit, req.Params.Cursor)
	if prob != nil {
		return gen.ListTaskExecutionsdefaultApplicationProblemPlusJSONResponse{Body: *prob, StatusCode: prob.Status}, nil
	}
	rows, next, err := h.svc.Executions(ctx, p, req.Id, page)
	switch {
	case errors.Is(err, ErrNotFound):
		return gen.ListTaskExecutions404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errTaskNotFound}, nil
	case err != nil:
		return nil, err
	}
	items := make([]gen.Run, len(rows))
	for i, r := range rows {
		items[i] = runs.ToAPI(r)
	}
	return gen.ListTaskExecutions200JSONResponse{Items: items, NextCursor: next}, nil
}

func task(t Task) gen.Task {
	name := t.AgentName
	out := gen.Task{
		Id: t.ID, AgentId: t.AgentID, AgentName: &name, WorkspaceId: t.WorkspaceID, Title: t.Title,
		Input: t.Input, Result: t.Result, Status: gen.RunStatus(t.Status), CreatedAt: t.CreatedAt,
	}
	if t.Latest != nil {
		r := runs.ToAPI(*t.Latest)
		out.LatestRun = &r
	}
	return out
}
