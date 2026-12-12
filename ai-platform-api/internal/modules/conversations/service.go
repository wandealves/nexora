// Package conversations cuida das conversas com agentes: cadastro,
// histórico, envio de mensagens (cria o Run e o entrega ao engine),
// interrupção e o stream de eventos (SSE) lido do Redis.
package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/runs"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

var (
	ErrNotFound         = errors.New("conversations: não encontrada")
	ErrAgentNotFound    = errors.New("conversations: agente não encontrado")
	ErrAgentNotActive   = errors.New("conversations: agente não está ativo")
	ErrArchived         = errors.New("conversations: conversa arquivada")
	ErrRunInProgress    = errors.New("conversations: já há uma execução ativa")
	ErrNoActiveRun      = errors.New("conversations: nenhuma execução ativa")
	ErrIdempotencyReuse = errors.New("conversations: Idempotency-Key usada em outra conversa")
)

// ValidationError lista os campos inválidos de uma requisição.
type ValidationError struct{ Fields []httpx.FieldError }

func (e *ValidationError) Error() string { return "conversations: dados inválidos" }

const (
	maxContent = 32000
	maxTitle   = 200
	// Tempo de fila somado ao timeout do agente para formar o prazo do Run.
	queueSlack = 30 * time.Second
)

type Service struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	runs *runs.Service
	log  *slog.Logger
}

func NewService(pool *pgxpool.Pool, rdb *redis.Client, rs *runs.Service, log *slog.Logger) *Service {
	return &Service{pool: pool, rdb: rdb, runs: rs, log: log}
}

type (
	Conversation = store.GetConversationRow
	Message      = store.GetMessageRow
	Run          = store.GetRunRow
)

// ============================================================== leitura

func (s *Service) List(ctx context.Context, p tenancy.Principal, agent *uuid.UUID, status *gen.ConversationStatus, page httpx.Page) ([]Conversation, *string, error) {
	var rows []store.ListConversationsRow
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		rows, err = store.New(tx).ListConversations(ctx, store.ListConversationsParams{
			AgentID: agent, Status: (*store.ConversationStatus)(status), Before: page.Before, RowLimit: page.FetchLimit(),
		})
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, next := httpx.Next(page, rows, func(r store.ListConversationsRow) uuid.UUID { return r.ID })
	out := make([]Conversation, len(rows))
	for i, r := range rows {
		out[i] = Conversation(r)
	}
	return out, next, nil
}

func (s *Service) Get(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Conversation, error) {
	var out Conversation
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		out, err = store.New(tx).GetConversation(ctx, id)
		return notFound(err, ErrNotFound)
	})
	return out, err
}

// Messages devolve uma página do histórico em ordem cronológica; o cursor
// leva às mensagens mais antigas.
func (s *Service) Messages(ctx context.Context, p tenancy.Principal, id uuid.UUID, page httpx.Page) ([]Message, *string, error) {
	var rows []store.ListMessagesRow
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if _, err := q.GetConversation(ctx, id); err != nil {
			return notFound(err, ErrNotFound)
		}
		var err error
		rows, err = q.ListMessages(ctx, store.ListMessagesParams{
			ConversationID: id, Before: page.Before, RowLimit: page.FetchLimit(),
		})
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, next := httpx.Next(page, rows, func(r store.ListMessagesRow) uuid.UUID { return r.ID })
	out := make([]Message, len(rows))
	for i, r := range rows {
		out[i] = Message(r)
	}
	slices.Reverse(out)
	return out, next, nil
}

// ============================================================== escrita

func (s *Service) Create(ctx context.Context, p tenancy.Principal, in gen.ConversationInput) (Conversation, error) {
	title := ""
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if utf8.RuneCountInString(title) > maxTitle {
		return Conversation{}, &ValidationError{Fields: []httpx.FieldError{{Field: "title", Message: fmt.Sprintf("no máximo %d caracteres", maxTitle)}}}
	}
	var out Conversation
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		agent, err := q.AgentForConversation(ctx, in.AgentId)
		if err != nil {
			return notFound(err, ErrAgentNotFound)
		}
		if agent.Status != store.AgentStatusActive || agent.CurrentVersionID == nil {
			return ErrAgentNotActive
		}
		id, err := q.InsertConversation(ctx, store.InsertConversationParams{
			OrganizationID: p.OrganizationID, OwnerUserID: p.UserID, WorkspaceID: agent.WorkspaceID,
			AgentID: agent.ID, Title: title,
		})
		if err != nil {
			return err
		}
		if err := audit(ctx, q, p, "conversation.created", id, map[string]any{"agent_id": agent.ID.String()}); err != nil {
			return err
		}
		out, err = q.GetConversation(ctx, id)
		return err
	})
	return out, err
}

func (s *Service) Archive(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Conversation, error) {
	var out Conversation
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		changed, err := q.ArchiveConversation(ctx, id)
		if err != nil {
			return err
		}
		if changed > 0 {
			if err := audit(ctx, q, p, "conversation.archived", id, nil); err != nil {
				return err
			}
		}
		out, err = q.GetConversation(ctx, id)
		return notFound(err, ErrNotFound)
	})
	return out, err
}

// SendResult é a mensagem do usuário e o Run que ela iniciou.
type SendResult struct {
	Message Message
	Run     Run
}

// Send grava a mensagem e cria o Run numa só transação; depois do commit
// publica o run.start. Se a publicação falhar, o Run fica 'queued' e o
// dispatcher tenta de novo: a resposta continua sendo 202.
func (s *Service) Send(ctx context.Context, p tenancy.Principal, id uuid.UUID, content string, idemKey *string) (SendResult, error) {
	if strings.TrimSpace(content) == "" {
		return SendResult{}, &ValidationError{Fields: []httpx.FieldError{{Field: "content", Message: "escreva uma mensagem"}}}
	}
	if utf8.RuneCountInString(content) > maxContent {
		return SendResult{}, &ValidationError{Fields: []httpx.FieldError{{Field: "content", Message: fmt.Sprintf("no máximo %d caracteres", maxContent)}}}
	}
	key := ""
	if idemKey != nil && strings.TrimSpace(*idemKey) != "" {
		// Escopo por usuário: a mesma chave de outra pessoa não colide.
		key = "idem:" + p.UserID.String() + ":" + strings.TrimSpace(*idemKey)
	}

	var (
		out   SendResult
		ref   runs.RunRef
		fresh bool
	)
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if key != "" {
			prev, err := q.GetRunByIdempotencyKey(ctx, key)
			if err == nil {
				return s.replay(ctx, q, id, prev, &out)
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		conv, err := q.LockConversation(ctx, id)
		if err != nil {
			return notFound(err, ErrNotFound)
		}
		if conv.Status != store.ConversationStatusActive {
			return ErrArchived
		}
		agent, err := q.AgentForConversation(ctx, conv.AgentID)
		if err != nil {
			return err
		}
		if agent.Status != store.AgentStatusActive || agent.CurrentVersionID == nil {
			return ErrAgentNotActive
		}
		if _, err := q.ActiveRunForConversation(ctx, &id); err == nil {
			return ErrRunInProgress
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		limits, timeout, err := snapshotLimits(agent.VersionSnapshot)
		if err != nil {
			return err
		}
		// IDs gerados aqui: a mensagem referencia o Run (messages.run_id) e a
		// chave de idempotência padrão usa o ID da mensagem.
		runID, err := uuid.NewV7()
		if err != nil {
			return err
		}
		msgID, err := uuid.NewV7()
		if err != nil {
			return err
		}
		correlation := runID.String()
		if key == "" {
			key = "msg:" + msgID.String()
		}
		deadline := time.Now().Add(time.Duration(timeout)*time.Second + queueSlack)
		if err := q.InsertRun(ctx, store.InsertRunParams{
			ID: runID, OrganizationID: p.OrganizationID, OwnerUserID: p.UserID, ConversationID: &id,
			AgentVersionID: *agent.CurrentVersionID, IdempotencyKey: key, Limits: limits,
			Deadline: &deadline, CorrelationID: correlation,
		}); err != nil {
			return mapRunInsert(err)
		}
		msg, err := q.InsertUserMessage(ctx, store.InsertUserMessageParams{
			ID: msgID, OrganizationID: p.OrganizationID, OwnerUserID: p.UserID, ConversationID: id,
			Content: content, RunID: &runID, CorrelationID: &correlation,
		})
		if err != nil {
			return err
		}
		if err := q.TouchConversation(ctx, id); err != nil {
			return err
		}
		if err := runs.Audit(ctx, q, p.OrganizationID, &p.UserID, "run.created", runID,
			map[string]any{"conversation_id": id.String(), "agent_version_id": agent.CurrentVersionID.String()}); err != nil {
			return err
		}
		run, err := q.GetRun(ctx, runID)
		if err != nil {
			return err
		}
		out = SendResult{Message: Message(msg), Run: run}
		ref = runs.RunRef{
			OrganizationID: p.OrganizationID, UserID: p.UserID, RunID: runID, ConversationID: id,
			InputMessageID: msg.ID, AgentVersionID: run.AgentVersionID, IdempotencyKey: key,
			Limits: limits, Deadline: run.Deadline, CorrelationID: correlation,
		}
		fresh = true
		return nil
	})
	if err != nil {
		return SendResult{}, err
	}
	if fresh {
		if err := s.runs.Publish(context.WithoutCancel(ctx), ref); err != nil {
			s.log.WarnContext(ctx, "run.start não publicado; o dispatcher tentará de novo",
				slog.String("run_id", ref.RunID.String()), slog.String("error", err.Error()))
		}
	}
	return out, nil
}

// replay devolve o resultado de um envio anterior com a mesma chave.
func (s *Service) replay(ctx context.Context, q *store.Queries, conversation, runID uuid.UUID, out *SendResult) error {
	run, err := q.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.ConversationID == nil || *run.ConversationID != conversation {
		return ErrIdempotencyReuse
	}
	msgID, err := q.RunInputMessage(ctx, &runID)
	if err != nil {
		return err
	}
	msg, err := q.GetMessage(ctx, msgID)
	if err != nil {
		return err
	}
	*out = SendResult{Message: msg, Run: run}
	return nil
}

// Stop interrompe o Run ativo. Na fila, o Go cancela direto; em execução,
// grava a flag que o engine consulta e o engine faz a transição.
func (s *Service) Stop(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Run, error) {
	var (
		out    Run
		queued bool
	)
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if _, err := q.LockConversation(ctx, id); err != nil {
			return notFound(err, ErrNotFound)
		}
		active, err := q.ActiveRunForConversation(ctx, &id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoActiveRun
		}
		if err != nil {
			return err
		}
		if active.Status == store.RunStatusQueued {
			code, msg := "cancelled", "Execução interrompida pelo usuário."
			changed, err := q.FinishRun(ctx, store.FinishRunParams{
				ID: active.ID, Expected: store.RunStatusQueued, Status: store.RunStatusCancelled,
				ErrorCode: &code, ErrorMessage: &msg,
			})
			if err != nil {
				return err
			}
			queued = changed > 0
		}
		if err := runs.Audit(ctx, q, p.OrganizationID, &p.UserID, "run.stop_requested", active.ID,
			map[string]any{"status": string(active.Status)}); err != nil {
			return err
		}
		out, err = q.GetRun(ctx, active.ID)
		return err
	})
	if err != nil {
		return Run{}, err
	}
	// A flag vale também para o Run que estava na fila: se o engine já o
	// tiver recebido, não começa.
	if err := s.rdb.Set(ctx, runs.CancelKey(out.ID), "1", runs.CancelFlagTTL).Err(); err != nil {
		return Run{}, err
	}
	if queued {
		s.runs.Notify(ctx, id, out.ID, string(store.RunStatusCancelled), "cancelled", "")
	}
	return out, nil
}

// ============================================================ auxiliares

type snapshotOnlyLimits struct {
	Limits runs.Limits `json:"limits"`
}

func snapshotLimits(raw []byte) (json.RawMessage, int, error) {
	var s snapshotOnlyLimits
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, 0, fmt.Errorf("conversations: snapshot inválido: %w", err)
	}
	timeout := s.Limits.TimeoutSeconds
	if timeout <= 0 {
		timeout = 300
	}
	limits, err := json.Marshal(s.Limits)
	return limits, timeout, err
}

// mapRunInsert traduz a corrida entre dois envios simultâneos na mesma
// conversa: o índice de Run ativo por conversa (ou a chave de
// idempotência repetida) recusa o segundo; quem repetir a chave depois do
// commit recebe o resultado do primeiro (replay).
func mapRunInsert(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return ErrRunInProgress
	}
	return err
}

func notFound(err, target error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return target
	}
	return err
}

func audit(ctx context.Context, q *store.Queries, p tenancy.Principal, action string, id uuid.UUID, meta map[string]any) error {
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
	user, rid := p.UserID, id.String()
	return q.InsertAuditLog(ctx, store.InsertAuditLogParams{
		OrganizationID: p.OrganizationID, ActorUserID: &user, ActorType: "user", Action: action,
		ResourceType: "conversation", ResourceID: &rid, Outcome: "succeeded", Metadata: raw,
	})
}
