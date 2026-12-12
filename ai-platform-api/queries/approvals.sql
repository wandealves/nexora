-- Approval Center (fatia 6). Toda consulta roda com o tenant da sessão
-- (RLS por organização e dono).

-- name: ListApprovals :many
SELECT ap.id, ap.run_id, ap.agent_id, a.name AS agent_name, ap.conversation_id, ap.task_id,
       ap.tool_name, ap.tool_version, ap.risk, ap.arguments_preview, ap.status, ap.reason,
       ap.decided_at, ap.expires_at, ap.created_at
FROM approvals ap
JOIN agents a ON a.id = ap.agent_id
WHERE ap.status = sqlc.arg(status)
ORDER BY ap.created_at DESC, ap.id DESC
LIMIT 100;

-- name: CountPendingApprovals :one
SELECT count(*) FROM approvals WHERE status = 'pending';

-- name: GetApproval :one
SELECT ap.id, ap.run_id, ap.agent_id, a.name AS agent_name, ap.conversation_id, ap.task_id,
       ap.tool_name, ap.tool_version, ap.risk, ap.arguments_preview, ap.status, ap.reason,
       ap.decided_at, ap.expires_at, ap.created_at
FROM approvals ap
JOIN agents a ON a.id = ap.agent_id
WHERE ap.id = $1;

-- name: LockApproval :one
SELECT id, run_id, conversation_id, status, expires_at FROM approvals WHERE id = $1 FOR UPDATE;

-- name: DecideApproval :execrows
UPDATE approvals
SET status = sqlc.arg(status), reason = sqlc.narg(reason),
    decided_by = sqlc.arg(decided_by), decided_at = now()
WHERE id = sqlc.arg(id) AND status = 'pending' AND expires_at > now();

-- name: CancelRunApprovals :execrows
UPDATE approvals SET status = 'cancelled', decided_at = now()
WHERE run_id = $1 AND status = 'pending';

-- name: RequeueWaitingRun :execrows
-- Volta à fila um Run que esperava decisão. O tempo parado não conta no
-- prazo; o Go publica o run.start logo em seguida (o dispatcher republica
-- se a publicação falhar).
UPDATE task_executions
SET status = 'queued',
    deadline = deadline + (now() - coalesce(waiting_since, now())),
    waiting_since = NULL,
    last_published_at = now(),
    publish_attempts = 0
WHERE id = $1 AND status = 'waiting_for_approval';

