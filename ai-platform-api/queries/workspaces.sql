-- Consultas iniciais. Rodam dentro de db.WithTenant: o RLS filtra por
-- organização, e o filtro explícito por organization_id fica como primeira
-- camada (seção 3.5 do documento de produto).

-- name: ListWorkspaces :many
SELECT id, name, description, is_default, created_at, updated_at
FROM workspaces
WHERE organization_id = sqlc.arg(organization_id)
  AND (sqlc.narg(after_id)::uuid IS NULL OR id < sqlc.narg(after_id)::uuid)
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);

-- name: GetWorkspace :one
SELECT id, name, description, is_default, created_at, updated_at
FROM workspaces
WHERE organization_id = sqlc.arg(organization_id) AND id = sqlc.arg(id);
