package memories

import (
	"context"
	"errors"
	"net/http"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/api/problem"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

type Handlers struct{ svc *Service }

func NewHandlers(svc *Service) *Handlers { return &Handlers{svc: svc} }

var (
	errMemoryNotFound = problem.NotFound("memory_not_found")
	unavailable       = problem.New(http.StatusServiceUnavailable, "embeddings_unavailable",
		"O serviço de embeddings está indisponível. Tente de novo em instantes.")
)

func (h *Handlers) ListMemories(ctx context.Context, req gen.ListMemoriesRequestObject) (gen.ListMemoriesResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, prob := problem.Page(req.Params.Limit, req.Params.Cursor)
	if prob != nil {
		return gen.ListMemories400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(*prob)}, nil
	}
	rows, next, err := h.svc.List(ctx, p, req.Params.AgentId, req.Params.Q, page)
	var verr *ValidationError
	switch {
	case errors.As(err, &verr):
		return gen.ListMemories400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.Validation(verr.Fields))}, nil
	case errors.Is(err, ErrUnavailable):
		return gen.ListMemories503ApplicationProblemPlusJSONResponse{ServiceUnavailableApplicationProblemPlusJSONResponse: gen.ServiceUnavailableApplicationProblemPlusJSONResponse(unavailable)}, nil
	case err != nil:
		return nil, err
	}
	items := make([]gen.Memory, len(rows))
	for i, m := range rows {
		items[i] = memory(m)
	}
	return gen.ListMemories200JSONResponse{Items: items, NextCursor: next}, nil
}

func (h *Handlers) CreateMemory(ctx context.Context, req gen.CreateMemoryRequestObject) (gen.CreateMemoryResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	m, err := h.svc.Create(ctx, p, *req.Body)
	var verr *ValidationError
	switch {
	case err == nil:
		return gen.CreateMemory201JSONResponse(memory(m)), nil
	case errors.As(err, &verr):
		return gen.CreateMemory400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.Validation(verr.Fields))}, nil
	case errors.Is(err, ErrAgentNotFound):
		return gen.CreateMemory400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(
			problem.New(http.StatusBadRequest, "agent_not_found", "Agente não encontrado."))}, nil
	case errors.Is(err, ErrExists):
		return gen.CreateMemory409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: problem.Conflict(
			"memory_exists", "Esta memória já está salva.")}, nil
	case errors.Is(err, ErrUnavailable):
		return gen.CreateMemory503ApplicationProblemPlusJSONResponse{ServiceUnavailableApplicationProblemPlusJSONResponse: gen.ServiceUnavailableApplicationProblemPlusJSONResponse(unavailable)}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) DeleteMemory(ctx context.Context, req gen.DeleteMemoryRequestObject) (gen.DeleteMemoryResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	switch err := h.svc.Delete(ctx, p, req.Id); {
	case err == nil:
		return gen.DeleteMemory204Response{}, nil
	case errors.Is(err, ErrNotFound):
		return gen.DeleteMemory404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errMemoryNotFound}, nil
	default:
		return nil, err
	}
}

func memory(m Memory) gen.Memory {
	return gen.Memory{
		Id: m.ID, AgentId: m.AgentID, Type: gen.MemoryType(m.Type), Content: m.Content, Source: m.Source,
		Confidence: m.Confidence, Sensitivity: gen.MemorySensitivity(m.Sensitivity), ExpiresAt: m.ExpiresAt,
		CreatedAt: m.CreatedAt, Score: m.Score,
	}
}
