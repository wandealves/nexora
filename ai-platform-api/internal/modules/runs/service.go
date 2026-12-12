// Package runs cuida das execuções (Runs) do lado do Go: o context token e
// o comando run.start enviados ao engine, a consulta do status e o
// dispatcher que republica comandos perdidos e encerra Runs vencidos
// (ajuste 2 da fatia 4 na spec do engine, seção 12.2).
package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/wandealves/nexora/ai-platform-api/internal/platform/broker"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

var ErrNotFound = errors.New("runs: não encontrado")

// Publisher é o broker (interface para os testes).
type Publisher interface {
	Publish(ctx context.Context, routingKey, messageID string, body []byte) error
}

type Service struct {
	pool   *pgxpool.Pool
	rdb    *redis.Client
	pub    Publisher
	signer *ContextSigner
	events *Events
	log    *slog.Logger
}

func NewService(pool *pgxpool.Pool, rdb *redis.Client, pub Publisher, signer *ContextSigner, log *slog.Logger) *Service {
	return &Service{pool: pool, rdb: rdb, pub: pub, signer: signer, events: NewEvents(rdb), log: log}
}

func (s *Service) Events() *Events { return s.events }

type Run = store.GetRunRow

func (s *Service) Get(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Run, error) {
	var out Run
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		out, err = store.New(tx).GetRun(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// Publish envia o run.start de um Run. Uma falha não desfaz nada: o Run
// continua 'queued' e o dispatcher republica depois.
func (s *Service) Publish(ctx context.Context, ref RunRef) error {
	cmd, err := s.signer.Command(ref)
	if err != nil {
		return err
	}
	body, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	return s.pub.Publish(ctx, broker.RouteRunStart, cmd.CommandID.String(), body)
}

// ============================================================ dispatcher

const (
	dispatchLockKey = 0x6e78_7275_6e73 // "nxruns": um dispatcher por vez no cluster
	dispatchBatch   = 100
)

// RunDispatcher roda Tick periodicamente até o contexto acabar.
func (s *Service) RunDispatcher(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
				s.log.ErrorContext(ctx, "dispatcher", slog.String("error", err.Error()))
			}
		}
	}
}

type dispatchRow struct {
	ID, Org, Owner, AgentVersion uuid.UUID
	Conversation, Task           *uuid.UUID
	Status                       store.RunStatus
	Action                       string
}

// Tick processa um lote. Só uma instância da API faz isso por vez
// (advisory lock de sessão); as outras pulam a rodada.
func (s *Service) Tick(ctx context.Context) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, int64(dispatchLockKey)).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return nil
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, int64(dispatchLockKey))
	}()

	rows, err := conn.Query(ctx, `
		SELECT id, organization_id, owner_user_id, conversation_id, task_id, agent_version_id, status, action
		FROM runs_needing_dispatch($1)`, dispatchBatch)
	if err != nil {
		return err
	}
	batch, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (dispatchRow, error) {
		var d dispatchRow
		err := r.Scan(&d.ID, &d.Org, &d.Owner, &d.Conversation, &d.Task, &d.AgentVersion, &d.Status, &d.Action)
		return d, err
	})
	if err != nil {
		return err
	}

	var errs []error
	for _, d := range batch {
		if err := s.dispatch(ctx, d); err != nil {
			errs = append(errs, fmt.Errorf("run %s (%s): %w", d.ID, d.Action, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) dispatch(ctx context.Context, d dispatchRow) error {
	p := tenancy.Principal{OrganizationID: d.Org, UserID: d.Owner}
	switch d.Action {
	case "publish":
		return s.PublishRun(ctx, p, d.ID)
	case "timeout":
		return s.finish(ctx, p, d, store.RunStatusTimedOut, "timed_out", "O tempo limite da execução terminou.")
	case "resume_limit":
		return s.finish(ctx, p, d, store.RunStatusFailed, "resume_limit",
			"A execução foi interrompida várias vezes e não pôde continuar.")
	case "dispatch_failed":
		return s.finish(ctx, p, d, store.RunStatusFailed, "dispatch_failed",
			"Não foi possível entregar a execução ao engine.")
	default:
		return fmt.Errorf("ação desconhecida %q", d.Action)
	}
}

// PublishRun (re)publica o run.start de um Run na fila, com um context
// token novo. Usado pelo dispatcher e ao retomar um Run depois de uma
// aprovação.
func (s *Service) PublishRun(ctx context.Context, p tenancy.Principal, id uuid.UUID) error {
	var ref RunRef
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		run, err := q.GetRun(ctx, id)
		if err != nil {
			return err
		}
		snapshot, err := q.AgentVersionSnapshot(ctx, run.AgentVersionID)
		if err != nil {
			return err
		}
		scopes, err := ToolScopes(snapshot)
		if err != nil {
			return err
		}
		ref = RunRef{
			OrganizationID: p.OrganizationID, UserID: p.UserID, RunID: id, ConversationID: run.ConversationID,
			TaskID: run.TaskID, AgentVersionID: run.AgentVersionID, IdempotencyKey: run.IdempotencyKey,
			Limits: run.Limits, Deadline: run.Deadline, CorrelationID: run.CorrelationID, Scopes: scopes,
		}
		if run.ConversationID != nil {
			msg, err := q.RunInputMessage(ctx, &id)
			if err != nil {
				return err
			}
			ref.InputMessageID = &msg
		}
		return q.MarkRunPublished(ctx, id)
	})
	if err != nil {
		return err
	}
	return s.Publish(ctx, ref)
}

// finish encerra o Run (se ainda estiver no status lido), avisa o engine
// para parar e o navegador pelo stream da conversa.
func (s *Service) finish(ctx context.Context, p tenancy.Principal, d dispatchRow, to store.RunStatus, code, msg string) error {
	var changed int64
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		var err error
		changed, err = q.FinishRun(ctx, store.FinishRunParams{
			ID: d.ID, Expected: d.Status, Status: to, ErrorCode: &code, ErrorMessage: &msg,
		})
		if err != nil || changed == 0 {
			return err
		}
		return Audit(ctx, q, p.OrganizationID, nil, "run."+string(to), d.ID, map[string]any{"error_code": code})
	})
	if err != nil || changed == 0 {
		return err
	}
	if err := s.rdb.Set(ctx, CancelKey(d.ID), "1", CancelFlagTTL).Err(); err != nil {
		s.log.WarnContext(ctx, "flag de cancelamento", slog.String("error", err.Error()))
	}
	if d.Conversation != nil { // tarefas são acompanhadas pelo Postgres, sem stream
		s.notify(ctx, *d.Conversation, d.ID, string(to), code, msg)
	}
	return nil
}

// notify é melhor esforço: o estado durável já está no Postgres.
func (s *Service) notify(ctx context.Context, conversation, run uuid.UUID, status, code, msg string) {
	if code != "" && code != "cancelled" {
		if err := s.events.Publish(ctx, conversation, run, "run.error", map[string]any{
			"code": code, "message": msg, "retryable": false,
		}); err != nil {
			s.log.WarnContext(ctx, "evento run.error", slog.String("error", err.Error()))
		}
	}
	if err := s.events.Publish(ctx, conversation, run, "run.status_changed", StatusChanged(status, code)); err != nil {
		s.log.WarnContext(ctx, "evento run.status_changed", slog.String("error", err.Error()))
	}
}

// Notify expõe o aviso para o módulo de conversas (cancelar Run na fila).
func (s *Service) Notify(ctx context.Context, conversation, run uuid.UUID, status, code, msg string) {
	s.notify(ctx, conversation, run, status, code, msg)
}

// Audit grava um evento de Run; user nil indica ação do sistema.
func Audit(ctx context.Context, q *store.Queries, org uuid.UUID, user *uuid.UUID, action string, run uuid.UUID, meta map[string]any) error {
	return AuditResource(ctx, q, org, user, action, "run", run, meta)
}

// AuditResource grava um evento de auditoria de qualquer recurso (ator:
// usuário, ou o sistema quando user é nil).
func AuditResource(ctx context.Context, q *store.Queries, org uuid.UUID, user *uuid.UUID, action, resourceType string, id uuid.UUID, meta map[string]any) error {
	if meta == nil {
		meta = map[string]any{}
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	actor, rid := "system", id.String()
	if user != nil {
		actor = "user"
	}
	return q.InsertRunAuditLog(ctx, store.InsertRunAuditLogParams{
		OrganizationID: org, ActorUserID: user, ActorType: actor, Action: action,
		ResourceType: resourceType, ResourceID: &rid, Metadata: raw,
	})
}
