-- Consultas da identidade. Todas rodam dentro de db.WithTenant; as etapas
-- anteriores ao tenant (login, registro, busca do refresh) usam as funções
-- auth_* do banco.

-- name: InsertRefreshToken :one
INSERT INTO refresh_tokens (organization_id, user_id, family_id, token_hash, expires_at)
VALUES (sqlc.arg(organization_id), sqlc.arg(user_id), sqlc.arg(family_id), sqlc.arg(token_hash), sqlc.arg(expires_at))
RETURNING id;

-- Compare-and-set: só troca um token ainda ativo. Zero linhas = reuso.
-- name: RotateRefreshToken :execrows
UPDATE refresh_tokens
SET revoked_at = now(), replaced_by = sqlc.arg(replaced_by)
WHERE id = sqlc.arg(id) AND revoked_at IS NULL;

-- name: RevokeRefreshFamily :execrows
UPDATE refresh_tokens
SET revoked_at = now()
WHERE family_id = sqlc.arg(family_id) AND revoked_at IS NULL;

-- name: GetSessionProfile :one
SELECT
  u.id AS user_id, u.name AS user_name, u.email AS user_email,
  u.created_at AS user_created_at, u.disabled_at,
  o.id AS organization_id, o.name AS organization_name, o.slug AS organization_slug,
  o.created_at AS organization_created_at,
  m.role, m.blocked_at
FROM memberships m
JOIN users u ON u.id = m.user_id
JOIN organizations o ON o.id = m.organization_id
WHERE m.organization_id = sqlc.arg(organization_id) AND m.user_id = sqlc.arg(user_id);

-- name: InsertAuditLog :exec
INSERT INTO audit_logs (
  organization_id, actor_user_id, actor_type, action, resource_type, resource_id, outcome, metadata
) VALUES (
  sqlc.arg(organization_id), sqlc.narg(actor_user_id), sqlc.arg(actor_type), sqlc.arg(action),
  sqlc.arg(resource_type), sqlc.narg(resource_id), sqlc.arg(outcome), sqlc.arg(metadata)
);
