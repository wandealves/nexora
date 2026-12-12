// Package approvals é o Approval Center: o dono decide os pedidos que os
// agentes fazem para ações de risco (spec do engine, fatia 6).
//
// O engine cria o pedido e pausa o Run (waiting_for_approval). Aqui a
// decisão é gravada, o Run volta à fila com o prazo empurrado pelo tempo
// parado e o run.start é publicado; o engine retoma do checkpoint e executa
// a ferramenta (aprovada) ou devolve a recusa ao modelo.
package approvals

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/api/problem"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/runs"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

var (
	ErrNotFound   = errors.New("approvals: não encontrado")
	ErrNotPending = errors.New("approvals: já decidido")
	ErrExpired    = errors.New("approvals: vencido")
)

const maxReason = 1000

// Runs é o que o módulo usa do serviço de Runs (interface para os testes).
type Runs interface {
	PublishRun(ctx context.Context, p tenancy.Principal, id uuid.UUID) error
	Events() *runs.Events
}

type Service struct {
	pool *pgxpool.Pool
	runs Runs
	log  *slog.Logger
	now  func() time.Time
}

func NewService(pool *pgxpool.Pool, r Runs, log *slog.Logger) *Service {
	return &Service{pool: pool, runs: r, log: log, now: time.Now}
}

type Approval = store.GetApprovalRow

func (s *Service) List(ctx context.Context, p tenancy.Principal, status store.ApprovalStatus) ([]Approval, int64, error) {
	var (
		out     []Approval
		pending int64
	)
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		rows, err := q.ListApprovals(ctx, status)
		if err != nil {
			return err
		}
		out = make([]Approval, len(rows))
		for i, r := range rows {
			out[i] = Approval(r)
		}
		pending, err = q.CountPendingApprovals(ctx)
		return err
	})
	return out, pending, err
}

func (s *Service) Get(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Approval, error) {
	var out Approval
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		out, err = store.New(tx).GetApproval(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// Decide aprova ou recusa um pedido pendente e retoma o Run.
func (s *Service) Decide(ctx context.Context, p tenancy.Principal, id uuid.UUID, approve bool, reason *string) (Approval, error) {
	status := store.ApprovalStatusRejected
	if approve {
		status = store.ApprovalStatusApproved
	}
	if reason != nil {
		r := strings.TrimSpace(*reason)
		if len(r) > maxReason {
			r = r[:maxReason]
		}
		reason = &r
		if r == "" {
			reason = nil
		}
	}
	var (
		out      Approval
		requeued bool
		lock     store.LockApprovalRow
	)
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		var err error
		lock, err = q.LockApproval(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if lock.Status != store.ApprovalStatusPending {
			return ErrNotPending
		}
		if !lock.ExpiresAt.After(s.now()) {
			return ErrExpired
		}
		n, err := q.DecideApproval(ctx, store.DecideApprovalParams{
			ID: id, Status: status, Reason: reason, DecidedBy: &p.UserID,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotPending
		}
		rq, err := q.RequeueWaitingRun(ctx, lock.RunID)
		if err != nil {
			return err
		}
		requeued = rq > 0
		meta := map[string]any{"run_id": lock.RunID.String()}
		if reason != nil {
			meta["has_reason"] = true
		}
		if err := runs.AuditResource(ctx, q, p.OrganizationID, &p.UserID, "approval."+string(status), "approval", id, meta); err != nil {
			return err
		}
		out, err = q.GetApproval(ctx, id)
		return err
	})
	if err != nil {
		return Approval{}, err
	}
	if lock.ConversationID != nil {
		s.event(ctx, *lock.ConversationID, lock.RunID, id, string(status))
	}
	if requeued {
		// Falha aqui não perde nada: o Run está na fila e o dispatcher
		// republica depois de 15 s.
		if err := s.runs.PublishRun(ctx, p, lock.RunID); err != nil {
			s.log.WarnContext(ctx, "publicar run após decisão", slog.String("error", err.Error()))
		}
	}
	return out, nil
}

func (s *Service) event(ctx context.Context, conversation, run, approval uuid.UUID, decision string) {
	err := s.runs.Events().Publish(ctx, conversation, run, "approval.decided", map[string]any{
		"approval_id": approval.String(), "decision": decision,
	})
	if err != nil {
		s.log.WarnContext(ctx, "evento approval.decided", slog.String("error", err.Error()))
	}
}

// RunExpirer vence pedidos sem decisão periodicamente. O Run volta à fila
// e o engine o encerra com approval_expired.
func (s *Service) RunExpirer(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.ExpireDue(ctx); err != nil && ctx.Err() == nil {
				s.log.ErrorContext(ctx, "expirar aprovações", slog.String("error", err.Error()))
			}
		}
	}
}

// ExpireDue vence um lote de pedidos; o dispatcher publica os Runs.
func (s *Service) ExpireDue(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
		SELECT approval_id, run_id, conversation_id FROM expire_approvals(100)`)
	if err != nil {
		return err
	}
	type expired struct {
		approval, run uuid.UUID
		conversation  *uuid.UUID
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (expired, error) {
		var e expired
		return e, r.Scan(&e.approval, &e.run, &e.conversation)
	})
	if err != nil {
		return err
	}
	for _, e := range list {
		if e.conversation != nil {
			s.event(ctx, *e.conversation, e.run, e.approval, string(store.ApprovalStatusExpired))
		}
	}
	return nil
}

// ============================================================ handlers

type Handlers struct{ svc *Service }

func NewHandlers(svc *Service) *Handlers { return &Handlers{svc: svc} }

func toAPI(a Approval) gen.Approval {
	args := map[string]any{}
	_ = json.Unmarshal(a.ArgumentsPreview, &args)
	return gen.Approval{
		Id: a.ID, RunId: a.RunID, AgentId: a.AgentID, AgentName: a.AgentName,
		ConversationId: a.ConversationID, TaskId: a.TaskID, ToolName: a.ToolName,
		ToolVersion: a.ToolVersion, Risk: gen.ToolRisk(a.Risk), Arguments: args,
		Status: gen.ApprovalStatus(a.Status), Reason: a.Reason, DecidedAt: a.DecidedAt,
		ExpiresAt: a.ExpiresAt, CreatedAt: a.CreatedAt,
	}
}

func (h *Handlers) ListApprovals(ctx context.Context, req gen.ListApprovalsRequestObject) (gen.ListApprovalsResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	status := store.ApprovalStatusPending
	if req.Params.Status != nil {
		status = store.ApprovalStatus(*req.Params.Status)
	}
	rows, pending, err := h.svc.List(ctx, p, status)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Approval, len(rows))
	for i, r := range rows {
		items[i] = toAPI(r)
	}
	return gen.ListApprovals200JSONResponse{Items: items, PendingCount: int(pending)}, nil
}

func (h *Handlers) GetApproval(ctx context.Context, req gen.GetApprovalRequestObject) (gen.GetApprovalResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	a, err := h.svc.Get(ctx, p, req.Id)
	switch {
	case errors.Is(err, ErrNotFound):
		return gen.GetApproval404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: problem.NotFound("approval_not_found")}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetApproval200JSONResponse(toAPI(a)), nil
}

func conflict(err error) (gen.ConflictApplicationProblemPlusJSONResponse, bool) {
	switch {
	case errors.Is(err, ErrNotPending):
		return problem.Conflict("approval_not_pending", "Este pedido já foi decidido."), true
	case errors.Is(err, ErrExpired):
		return problem.Conflict("approval_expired", "O prazo deste pedido terminou."), true
	}
	return gen.ConflictApplicationProblemPlusJSONResponse{}, false
}

func (h *Handlers) ApproveApproval(ctx context.Context, req gen.ApproveApprovalRequestObject) (gen.ApproveApprovalResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	a, err := h.svc.Decide(ctx, p, req.Id, true, nil)
	if c, ok := conflict(err); ok {
		return gen.ApproveApproval409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: c}, nil
	}
	switch {
	case errors.Is(err, ErrNotFound):
		return gen.ApproveApproval404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: problem.NotFound("approval_not_found")}, nil
	case err != nil:
		return nil, err
	}
	return gen.ApproveApproval200JSONResponse(toAPI(a)), nil
}

func (h *Handlers) RejectApproval(ctx context.Context, req gen.RejectApprovalRequestObject) (gen.RejectApprovalResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	var reason *string
	if req.Body != nil {
		reason = req.Body.Reason
	}
	if reason != nil && len(*reason) > maxReason {
		return gen.RejectApproval400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(
			problem.New(http.StatusBadRequest, "reason_too_long", "O motivo passa de 1000 caracteres."))}, nil
	}
	a, err := h.svc.Decide(ctx, p, req.Id, false, reason)
	if c, ok := conflict(err); ok {
		return gen.RejectApproval409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: c}, nil
	}
	switch {
	case errors.Is(err, ErrNotFound):
		return gen.RejectApproval404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: problem.NotFound("approval_not_found")}, nil
	case err != nil:
		return nil, err
	}
	return gen.RejectApproval200JSONResponse(toAPI(a)), nil
}
