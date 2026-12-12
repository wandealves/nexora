-- Tarefas assíncronas. Sempre sob RLS (db.WithTenant). Toda tarefa nasce
-- com um Run na mesma transação, então o último Run sempre existe.

-- name: InsertTask :exec
INSERT INTO tasks (id, organization_id, owner_user_id, workspace_id, agent_id, title, input)
VALUES (sqlc.arg(id), sqlc.arg(organization_id), sqlc.arg(owner_user_id), sqlc.arg(workspace_id),
        sqlc.arg(agent_id), sqlc.arg(title), sqlc.arg(input));

-- name: ListTasks :many
SELECT t.id, t.agent_id, a.name AS agent_name, t.workspace_id, t.title, t.input, t.result,
       t.created_at, l.id AS latest_run_id, l.status
FROM tasks t
JOIN agents a ON a.id = t.agent_id
JOIN LATERAL (
  SELECT e.id, e.status FROM task_executions e
  WHERE e.task_id = t.id ORDER BY e.created_at DESC, e.id DESC LIMIT 1
) l ON true
WHERE (sqlc.narg(agent_id)::uuid IS NULL OR t.agent_id = sqlc.narg(agent_id)::uuid)
  AND (sqlc.narg(status)::run_status IS NULL OR l.status = sqlc.narg(status)::run_status)
  AND (sqlc.narg(before)::uuid IS NULL OR t.id < sqlc.narg(before)::uuid)
ORDER BY t.id DESC
LIMIT sqlc.arg(row_limit);

-- name: GetTask :one
SELECT t.id, t.agent_id, a.name AS agent_name, t.workspace_id, t.title, t.input, t.result,
       t.created_at, l.id AS latest_run_id, l.status
FROM tasks t
JOIN agents a ON a.id = t.agent_id
JOIN LATERAL (
  SELECT e.id, e.status FROM task_executions e
  WHERE e.task_id = t.id ORDER BY e.created_at DESC, e.id DESC LIMIT 1
) l ON true
WHERE t.id = $1;

-- name: LockTask :one
SELECT id FROM tasks WHERE id = $1 FOR UPDATE;

-- name: ActiveRunForTask :one
SELECT id, status FROM task_executions
WHERE task_id = $1
  AND status IN ('queued', 'running', 'waiting_for_approval', 'waiting_for_input')
FOR UPDATE;

-- name: ListTaskRuns :many
SELECT id, task_id, conversation_id, agent_version_id, status, idempotency_key, limits, deadline,
       input_tokens, output_tokens, cost_usd::text AS cost_usd, error_code, error_message, correlation_id,
       created_at, started_at, finished_at
FROM task_executions
WHERE task_id = sqlc.arg(task_id)
  AND (sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before)::uuid)
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);
