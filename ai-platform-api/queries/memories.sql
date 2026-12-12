-- Memórias do usuário. Sempre sob RLS; as consultas com vetor (busca e
-- gravação) ficam em SQL direto no módulo, porque o sqlc não conhece o tipo
-- vector do pgvector.

-- name: ListMemories :many
SELECT id, agent_id, type, content, source, confidence, sensitivity, expires_at, created_at
FROM memories
WHERE (sqlc.narg(agent_id)::uuid IS NULL OR agent_id = sqlc.narg(agent_id)::uuid)
  AND (sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before)::uuid)
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);

-- name: DeleteMemory :execrows
DELETE FROM memories WHERE id = $1;

-- name: AgentExists :one
SELECT EXISTS (SELECT 1 FROM agents WHERE id = $1);
