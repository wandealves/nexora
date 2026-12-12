-- Conversas, mensagens e execuções (Runs) de conversa. Sempre sob RLS
-- (db.WithTenant): organização e dono vêm do token, nunca do corpo.

-- name: ListConversations :many
SELECT c.id, c.workspace_id, c.agent_id, a.name AS agent_name, c.title, c.status,
       c.last_message_at, c.created_at, c.updated_at, ar.id AS active_run_id
FROM conversations c
JOIN agents a ON a.id = c.agent_id
-- No máximo um Run ativo por conversa (índice único parcial).
LEFT JOIN task_executions ar
  ON ar.conversation_id = c.id
 AND ar.status IN ('queued', 'running', 'waiting_for_approval', 'waiting_for_input')
WHERE (sqlc.narg(agent_id)::uuid IS NULL OR c.agent_id = sqlc.narg(agent_id)::uuid)
  AND (sqlc.narg(status)::conversation_status IS NULL OR c.status = sqlc.narg(status)::conversation_status)
  AND (sqlc.narg(before)::uuid IS NULL OR c.id < sqlc.narg(before)::uuid)
ORDER BY c.id DESC
LIMIT sqlc.arg(row_limit);

-- name: GetConversation :one
SELECT c.id, c.workspace_id, c.agent_id, a.name AS agent_name, c.title, c.status,
       c.last_message_at, c.created_at, c.updated_at, ar.id AS active_run_id
FROM conversations c
JOIN agents a ON a.id = c.agent_id
-- No máximo um Run ativo por conversa (índice único parcial).
LEFT JOIN task_executions ar
  ON ar.conversation_id = c.id
 AND ar.status IN ('queued', 'running', 'waiting_for_approval', 'waiting_for_input')
WHERE c.id = $1;

-- name: LockConversation :one
SELECT id, agent_id, status FROM conversations WHERE id = $1 FOR UPDATE;

-- name: InsertConversation :one
INSERT INTO conversations (organization_id, owner_user_id, workspace_id, agent_id, title)
VALUES (sqlc.arg(organization_id), sqlc.arg(owner_user_id), sqlc.arg(workspace_id),
        sqlc.arg(agent_id), sqlc.arg(title))
RETURNING id;

-- name: ArchiveConversation :execrows
UPDATE conversations SET status = 'archived' WHERE id = $1 AND status = 'active';

-- name: TouchConversation :exec
UPDATE conversations SET last_message_at = now() WHERE id = $1;

-- name: AgentForConversation :one
-- Agente com a versão publicada atual (snapshot) para abrir conversa ou
-- criar um Run.
SELECT a.id, a.workspace_id, a.status, a.current_version_id,
       v.snapshot AS version_snapshot
FROM agents a
LEFT JOIN agent_versions v ON v.id = a.current_version_id
WHERE a.id = $1;

-- name: ListMessages :many
-- Página do mais novo para o mais antigo; o serviço inverte para exibir.
SELECT id, conversation_id, role, content, tool_calls, tool_call_id, run_id, created_at
FROM messages
WHERE conversation_id = sqlc.arg(conversation_id)
  AND (sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before)::uuid)
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);

-- name: InsertUserMessage :one
-- run_id liga a mensagem ao Run que ela iniciou: o dispatcher a usa para
-- montar de novo o comando run.start.
INSERT INTO messages (id, organization_id, owner_user_id, conversation_id, role, content, run_id,
                      correlation_id)
VALUES (sqlc.arg(id), sqlc.arg(organization_id), sqlc.arg(owner_user_id), sqlc.arg(conversation_id),
        'user', sqlc.arg(content), sqlc.arg(run_id), sqlc.arg(correlation_id))
RETURNING id, conversation_id, role, content, tool_calls, tool_call_id, run_id, created_at;

-- name: GetMessage :one
SELECT id, conversation_id, role, content, tool_calls, tool_call_id, run_id, created_at
FROM messages WHERE id = $1;

-- name: InsertRun :exec
-- Run de conversa (conversation_id) ou de tarefa (task_id), nunca os dois.
INSERT INTO task_executions (id, organization_id, owner_user_id, conversation_id, task_id,
                             agent_version_id, idempotency_key, limits, deadline, correlation_id,
                             last_published_at)
VALUES (sqlc.arg(id), sqlc.arg(organization_id), sqlc.arg(owner_user_id), sqlc.narg(conversation_id),
        sqlc.narg(task_id), sqlc.arg(agent_version_id), sqlc.arg(idempotency_key), sqlc.arg(limits),
        sqlc.arg(deadline), sqlc.arg(correlation_id), now());

-- name: AgentVersionSnapshot :one
SELECT snapshot FROM agent_versions WHERE id = $1;

-- name: RunInputMessage :one
-- Mensagem do usuário que iniciou o Run (para republicar o comando).
SELECT id FROM messages WHERE run_id = $1 AND role = 'user' ORDER BY id LIMIT 1;

-- name: GetRun :one
SELECT id, task_id, conversation_id, agent_version_id, status, idempotency_key, limits, deadline,
       input_tokens, output_tokens, cost_usd::text AS cost_usd, error_code, error_message, correlation_id,
       created_at, started_at, finished_at
FROM task_executions WHERE id = $1;

-- name: GetRunByIdempotencyKey :one
SELECT id FROM task_executions WHERE idempotency_key = $1;

-- name: ActiveRunForConversation :one
SELECT id, status FROM task_executions
WHERE conversation_id = $1
  AND status IN ('queued', 'running', 'waiting_for_approval', 'waiting_for_input')
FOR UPDATE;

-- name: FinishRun :execrows
-- Transição final feita pelo Go (cancelar Run ainda na fila, prazo
-- vencido, retomadas esgotadas). Só vale se o status ainda for o esperado.
UPDATE task_executions
SET status = sqlc.arg(status), error_code = sqlc.narg(error_code),
    error_message = sqlc.narg(error_message), finished_at = now()
WHERE id = sqlc.arg(id) AND status = sqlc.arg(expected);

-- name: MarkRunPublished :exec
UPDATE task_executions
SET publish_attempts = publish_attempts + 1, last_published_at = now()
WHERE id = $1;

-- name: InsertRunAuditLog :exec
INSERT INTO audit_logs (organization_id, actor_user_id, actor_type, action, resource_type,
                        resource_id, outcome, metadata)
VALUES (sqlc.arg(organization_id), sqlc.narg(actor_user_id), sqlc.arg(actor_type), sqlc.arg(action),
        sqlc.arg(resource_type), sqlc.arg(resource_id), 'succeeded', sqlc.arg(metadata));
