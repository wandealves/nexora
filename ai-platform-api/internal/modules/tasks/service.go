// Package tasks cuida das tarefas assíncronas: o usuário entrega um pedido
// a um agente, que executa fora de uma conversa. A tarefa e o Run nascem na
// mesma transação; depois do commit o run.start vai ao engine (o dispatcher
// republica se falhar). O resultado é gravado pelo engine em tasks.result e
// acompanhado por consulta (GET /tasks/{id}).
package tasks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	ErrNotFound         = errors.New("tasks: não encontrada")
	ErrAgentNotFound    = errors.New("tasks: agente não encontrado")
	ErrAgentNotActive   = errors.New("tasks: agente não está ativo")
	ErrNoActiveRun      = errors.New("tasks: nenhuma execução ativa")
	ErrIdempotencyReuse = errors.New("tasks: Idempotency-Key usada fora de tarefas")
)

// ValidationError lista os campos inválidos de uma requisição.
type ValidationError struct{ Fields []httpx.FieldError }

func (e *ValidationError) Error() string { return "tasks: dados inválidos" }

const (
	maxInput = 32000
	maxTitle = 200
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

// Task é a tarefa com o status e o Run mais recente.
type Task struct {
	store.GetTaskRow
	Latest *runs.Run
}

// ============================================================== leitura

func (s *Service) List(ctx context.Context, p tenancy.Principal, agent *uuid.UUID, status *gen.RunStatus, page httpx.Page) ([]store.ListTasksRow, *string, error) {
	var rows []store.ListTasksRow
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		rows, err = store.New(tx).ListTasks(ctx, store.ListTasksParams{
			AgentID: agent, Status: (*store.RunStatus)(status), Before: page.Before, RowLimit: page.FetchLimit(),
		})
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, next := httpx.Next(page, rows, func(r store.ListTasksRow) uuid.UUID { return r.ID })
	return rows, next, nil
}

func (s *Service) Get(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Task, error) {
	var out Task
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		out, err = load(ctx, store.New(tx), id)
		return err
	})
	return out, err
}

func load(ctx context.Context, q *store.Queries, id uuid.UUID) (Task, error) {
	row, err := q.GetTask(ctx, id)
	if err != nil {
		return Task{}, notFound(err, ErrNotFound)
	}
	run, err := q.GetRun(ctx, row.LatestRunID)
	if err != nil {
		return Task{}, err
	}
	return Task{GetTaskRow: row, Latest: &run}, nil
}

// Executions lista os Runs da tarefa, do mais novo para o mais antigo.
func (s *Service) Executions(ctx context.Context, p tenancy.Principal, id uuid.UUID, page httpx.Page) ([]runs.Run, *string, error) {
	var rows []store.ListTaskRunsRow
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if _, err := q.GetTask(ctx, id); err != nil {
			return notFound(err, ErrNotFound)
		}
		var err error
		rows, err = q.ListTaskRuns(ctx, store.ListTaskRunsParams{TaskID: &id, Before: page.Before, RowLimit: page.FetchLimit()})
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, next := httpx.Next(page, rows, func(r store.ListTaskRunsRow) uuid.UUID { return r.ID })
	out := make([]runs.Run, len(rows))
	for i, r := range rows {
		out[i] = runs.Run(r)
	}
	return out, next, nil
}

// ============================================================== escrita

// Create grava a tarefa e o Run numa só transação e publica o run.start
// depois do commit. A mesma Idempotency-Key devolve a tarefa já criada.
func (s *Service) Create(ctx context.Context, p tenancy.Principal, in gen.TaskInput, idemKey *string) (Task, error) {
	title := ""
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	var fields []httpx.FieldError
	if strings.TrimSpace(in.Input) == "" {
		fields = append(fields, httpx.FieldError{Field: "input", Message: "descreva a tarefa"})
	} else if utf8.RuneCountInString(in.Input) > maxInput {
		fields = append(fields, httpx.FieldError{Field: "input", Message: fmt.Sprintf("no máximo %d caracteres", maxInput)})
	}
	if utf8.RuneCountInString(title) > maxTitle {
		fields = append(fields, httpx.FieldError{Field: "title", Message: fmt.Sprintf("no máximo %d caracteres", maxTitle)})
	}
	if len(fields) > 0 {
		return Task{}, &ValidationError{Fields: fields}
	}
	key := ""
	if idemKey != nil && strings.TrimSpace(*idemKey) != "" {
		// Escopo por usuário: a mesma chave de outra pessoa não colide.
		key = "idem:" + p.UserID.String() + ":" + strings.TrimSpace(*idemKey)
	}

	var (
		out   Task
		ref   runs.RunRef
		fresh bool
	)
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if key != "" {
			prev, err := q.GetRunByIdempotencyKey(ctx, key)
			if err == nil {
				run, err := q.GetRun(ctx, prev)
				if err != nil {
					return err
				}
				if run.TaskID == nil {
					return ErrIdempotencyReuse
				}
				out, err = load(ctx, q, *run.TaskID)
				return err
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		agent, err := q.AgentForConversation(ctx, in.AgentId)
		if err != nil {
			return notFound(err, ErrAgentNotFound)
		}
		if agent.Status != store.AgentStatusActive || agent.CurrentVersionID == nil {
			return ErrAgentNotActive
		}
		limits, timeout, err := runs.SnapshotLimits(agent.VersionSnapshot)
		if err != nil {
			return err
		}
		scopes, err := runs.ToolScopes(agent.VersionSnapshot)
		if err != nil {
			return err
		}
		taskID, err := uuid.NewV7()
		if err != nil {
			return err
		}
		runID, err := uuid.NewV7()
		if err != nil {
			return err
		}
		if key == "" {
			key = "task:" + taskID.String()
		}
		if err := q.InsertTask(ctx, store.InsertTaskParams{
			ID: taskID, OrganizationID: p.OrganizationID, OwnerUserID: p.UserID, WorkspaceID: agent.WorkspaceID,
			AgentID: agent.ID, Title: title, Input: in.Input,
		}); err != nil {
			return err
		}
		correlation := runID.String()
		deadline := time.Now().Add(time.Duration(timeout)*time.Second + queueSlack)
		if err := q.InsertRun(ctx, store.InsertRunParams{
			ID: runID, OrganizationID: p.OrganizationID, OwnerUserID: p.UserID, TaskID: &taskID,
			AgentVersionID: *agent.CurrentVersionID, IdempotencyKey: key, Limits: limits,
			Deadline: &deadline, CorrelationID: correlation,
		}); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" {
				// Dois envios simultâneos com a mesma chave: o segundo repete.
				return ErrIdempotencyReuse
			}
			return err
		}
		if err := runs.AuditResource(ctx, q, p.OrganizationID, &p.UserID, "task.created", "task", taskID,
			map[string]any{"agent_id": agent.ID.String(), "run_id": runID.String()}); err != nil {
			return err
		}
		if err := runs.Audit(ctx, q, p.OrganizationID, &p.UserID, "run.created", runID,
			map[string]any{"task_id": taskID.String(), "agent_version_id": agent.CurrentVersionID.String()}); err != nil {
			return err
		}
		out, err = load(ctx, q, taskID)
		if err != nil {
			return err
		}
		ref = runs.RunRef{
			OrganizationID: p.OrganizationID, UserID: p.UserID, RunID: runID, TaskID: &taskID,
			AgentVersionID: *agent.CurrentVersionID, IdempotencyKey: key, Limits: limits,
			Deadline: &deadline, CorrelationID: correlation, Scopes: scopes,
		}
		fresh = true
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	if fresh {
		if err := s.runs.Publish(context.WithoutCancel(ctx), ref); err != nil {
			s.log.WarnContext(ctx, "run.start não publicado; o dispatcher tentará de novo",
				slog.String("run_id", ref.RunID.String()), slog.String("error", err.Error()))
		}
	}
	return out, nil
}

// Cancel interrompe a execução em andamento. Na fila, o Go cancela direto;
// em execução, grava a flag que o engine consulta.
func (s *Service) Cancel(ctx context.Context, p tenancy.Principal, id uuid.UUID) (Task, error) {
	var (
		out    Task
		active store.ActiveRunForTaskRow
	)
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if _, err := q.LockTask(ctx, id); err != nil {
			return notFound(err, ErrNotFound)
		}
		var err error
		active, err = q.ActiveRunForTask(ctx, &id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoActiveRun
		}
		if err != nil {
			return err
		}
		if active.Status == store.RunStatusQueued || active.Status == store.RunStatusWaitingForApproval {
			code, msg := "cancelled", "Tarefa cancelada pelo usuário."
			if _, err := q.FinishRun(ctx, store.FinishRunParams{
				ID: active.ID, Expected: active.Status, Status: store.RunStatusCancelled,
				ErrorCode: &code, ErrorMessage: &msg,
			}); err != nil {
				return err
			}
			if _, err := q.CancelRunApprovals(ctx, active.ID); err != nil {
				return err
			}
		}
		if err := runs.Audit(ctx, q, p.OrganizationID, &p.UserID, "run.stop_requested", active.ID,
			map[string]any{"status": string(active.Status), "task_id": id.String()}); err != nil {
			return err
		}
		out, err = load(ctx, q, id)
		return err
	})
	if err != nil {
		return Task{}, err
	}
	// A flag vale também para o Run que estava na fila: se o engine já o
	// tiver recebido, não começa.
	if err := s.rdb.Set(ctx, runs.CancelKey(active.ID), "1", runs.CancelFlagTTL).Err(); err != nil {
		return Task{}, err
	}
	return out, nil
}

func notFound(err, target error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return target
	}
	return err
}
