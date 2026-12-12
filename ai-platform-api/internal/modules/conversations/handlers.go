package conversations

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

// Handlers implementa as operações de conversas e GET /runs/{id}.
type Handlers struct {
	svc  *Service
	runs *runs.Service
}

func NewHandlers(svc *Service, rs *runs.Service) *Handlers { return &Handlers{svc: svc, runs: rs} }

var (
	errConversationNotFound = problem.NotFound("conversation_not_found")
	errRunNotFound          = problem.NotFound("run_not_found")
	agentNotActive          = problem.Conflict("agent_not_active", "O agente precisa estar ativo, com uma versão publicada.")
	conversationArchived    = problem.Conflict("conversation_archived", "Conversas arquivadas não recebem mensagens.")
	runInProgress           = problem.Conflict("run_in_progress", "O agente ainda está respondendo. Aguarde ou interrompa a resposta.")
	noActiveRun             = problem.Conflict("no_active_run", "Não há resposta em andamento.")
	idempotencyReuse        = problem.Conflict("idempotency_key_reused", "Esta Idempotency-Key já foi usada em outra conversa.")
)

func (h *Handlers) ListConversations(ctx context.Context, req gen.ListConversationsRequestObject) (gen.ListConversationsResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, prob := problem.Page(req.Params.Limit, req.Params.Cursor)
	if prob != nil {
		return gen.ListConversationsdefaultApplicationProblemPlusJSONResponse{Body: *prob, StatusCode: prob.Status}, nil
	}
	rows, next, err := h.svc.List(ctx, p, req.Params.AgentId, req.Params.Status, page)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Conversation, len(rows))
	for i, r := range rows {
		items[i] = conversation(r)
	}
	return gen.ListConversations200JSONResponse{Items: items, NextCursor: next}, nil
}

func (h *Handlers) CreateConversation(ctx context.Context, req gen.CreateConversationRequestObject) (gen.CreateConversationResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	c, err := h.svc.Create(ctx, p, *req.Body)
	var verr *ValidationError
	switch {
	case err == nil:
		return gen.CreateConversation201JSONResponse(conversation(c)), nil
	case errors.As(err, &verr):
		return gen.CreateConversation400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.Validation(verr.Fields))}, nil
	case errors.Is(err, ErrAgentNotFound):
		// O agente pode ser de outro usuário: mesma resposta de inexistente.
		return gen.CreateConversation400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(
			problem.New(http.StatusBadRequest, "agent_not_found", "Agente não encontrado."))}, nil
	case errors.Is(err, ErrAgentNotActive):
		return gen.CreateConversation409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: agentNotActive}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) GetConversation(ctx context.Context, req gen.GetConversationRequestObject) (gen.GetConversationResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	c, err := h.svc.Get(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.GetConversation200JSONResponse(conversation(c)), nil
	case errors.Is(err, ErrNotFound):
		return gen.GetConversation404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errConversationNotFound}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) ArchiveConversation(ctx context.Context, req gen.ArchiveConversationRequestObject) (gen.ArchiveConversationResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	c, err := h.svc.Archive(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.ArchiveConversation200JSONResponse(conversation(c)), nil
	case errors.Is(err, ErrNotFound):
		return gen.ArchiveConversation404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errConversationNotFound}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) ListMessages(ctx context.Context, req gen.ListMessagesRequestObject) (gen.ListMessagesResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, prob := problem.Page(req.Params.Limit, req.Params.Cursor)
	if prob != nil {
		return gen.ListMessagesdefaultApplicationProblemPlusJSONResponse{Body: *prob, StatusCode: prob.Status}, nil
	}
	rows, next, err := h.svc.Messages(ctx, p, req.Id, page)
	switch {
	case err == nil:
	case errors.Is(err, ErrNotFound):
		return gen.ListMessages404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errConversationNotFound}, nil
	default:
		return nil, err
	}
	items := make([]gen.Message, len(rows))
	for i, r := range rows {
		items[i] = message(r)
	}
	return gen.ListMessages200JSONResponse{Items: items, NextCursor: next}, nil
}

func (h *Handlers) SendMessage(ctx context.Context, req gen.SendMessageRequestObject) (gen.SendMessageResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	res, err := h.svc.Send(ctx, p, req.Id, req.Body.Content, req.Params.IdempotencyKey)
	var verr *ValidationError
	switch {
	case err == nil:
		return gen.SendMessage202JSONResponse{Message: message(res.Message), Run: run(res.Run)}, nil
	case errors.As(err, &verr):
		return gen.SendMessage400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.Validation(verr.Fields))}, nil
	case errors.Is(err, ErrNotFound):
		return gen.SendMessage404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errConversationNotFound}, nil
	case errors.Is(err, ErrArchived):
		return gen.SendMessage409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conversationArchived}, nil
	case errors.Is(err, ErrAgentNotActive):
		return gen.SendMessage409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: agentNotActive}, nil
	case errors.Is(err, ErrRunInProgress):
		return gen.SendMessage409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: runInProgress}, nil
	case errors.Is(err, ErrIdempotencyReuse):
		return gen.SendMessage409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: idempotencyReuse}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) StopConversation(ctx context.Context, req gen.StopConversationRequestObject) (gen.StopConversationResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	r, err := h.svc.Stop(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.StopConversation202JSONResponse(run(r)), nil
	case errors.Is(err, ErrNotFound):
		return gen.StopConversation404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errConversationNotFound}, nil
	case errors.Is(err, ErrNoActiveRun):
		return gen.StopConversation409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: noActiveRun}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) StreamConversationEvents(ctx context.Context, req gen.StreamConversationEventsRequestObject) (gen.StreamConversationEventsResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	body, err := h.svc.Stream(ctx, p, req.Id, req.Params.LastEventID)
	switch {
	case err == nil:
		return gen.StreamConversationEvents200TexteventStreamResponse{Body: body}, nil
	case errors.Is(err, ErrNotFound):
		return gen.StreamConversationEvents404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errConversationNotFound}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) GetRun(ctx context.Context, req gen.GetRunRequestObject) (gen.GetRunResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	r, err := h.runs.Get(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.GetRun200JSONResponse(run(r)), nil
	case errors.Is(err, runs.ErrNotFound):
		return gen.GetRun404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: errRunNotFound}, nil
	default:
		return nil, err
	}
}

// ============================================================ conversões

func conversation(c Conversation) gen.Conversation {
	return gen.Conversation{
		Id: c.ID, WorkspaceId: c.WorkspaceID, AgentId: c.AgentID, AgentName: c.AgentName, Title: c.Title,
		Status: gen.ConversationStatus(c.Status), LastMessageAt: c.LastMessageAt, ActiveRunId: c.ActiveRunID,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
}

func message(m Message) gen.Message {
	return gen.Message{
		Id: m.ID, ConversationId: m.ConversationID, Role: gen.MessageRole(m.Role), Content: m.Content,
		RunId: m.RunID, ToolCallId: m.ToolCallID, CreatedAt: m.CreatedAt,
	}
}

func run(r Run) gen.Run {
	out := gen.Run{
		Id: r.ID, TaskId: r.TaskID, ConversationId: r.ConversationID, AgentVersionId: r.AgentVersionID,
		Status: gen.RunStatus(r.Status), ErrorCode: r.ErrorCode, ErrorMessage: r.ErrorMessage,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
	}
	if r.InputTokens > 0 || r.OutputTokens > 0 || r.Status != store.RunStatusQueued {
		out.Usage = &gen.RunUsage{
			InputTokens: int(r.InputTokens), OutputTokens: int(r.OutputTokens), CostUsd: gen.Decimal(r.CostUsd),
		}
	}
	return out
}
