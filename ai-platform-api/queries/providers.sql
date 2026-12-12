-- Provedores, modelos e credenciais. Todas as consultas rodam sob RLS
-- (db.WithTenant): só enxergam registros do usuário e da organização atuais.

-- name: InsertCredential :exec
INSERT INTO credentials (id, organization_id, owner_user_id, kind, key_id, nonce, ciphertext)
VALUES (sqlc.arg(id), sqlc.arg(organization_id), sqlc.arg(owner_user_id), 'api_key',
        sqlc.arg(key_id), sqlc.arg(nonce), sqlc.arg(ciphertext));

-- name: GetActiveCredential :one
SELECT id, organization_id, key_id, nonce, ciphertext
FROM credentials
WHERE id = sqlc.arg(id) AND revoked_at IS NULL;

-- name: DeleteCredential :exec
DELETE FROM credentials WHERE id = sqlc.arg(id);

-- name: InsertProvider :one
INSERT INTO ai_providers (organization_id, owner_user_id, name, type, base_url, credential_id, timeout_seconds)
VALUES (sqlc.arg(organization_id), sqlc.arg(owner_user_id), sqlc.arg(name), sqlc.arg(type),
        sqlc.arg(base_url), sqlc.narg(credential_id), sqlc.arg(timeout_seconds))
RETURNING id, name, type, base_url, credential_id, timeout_seconds, last_test, created_at, updated_at;

-- name: GetProvider :one
SELECT id, name, type, base_url, credential_id, timeout_seconds, last_test, created_at, updated_at
FROM ai_providers
WHERE id = sqlc.arg(id);

-- name: ListProviders :many
-- Mais recentes primeiro; o cursor é o id (UUIDv7, ordenado pelo tempo).
SELECT id, name, type, base_url, credential_id, timeout_seconds, last_test, created_at, updated_at
FROM ai_providers
WHERE sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before)::uuid
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);

-- name: UpdateProvider :one
UPDATE ai_providers
SET name = sqlc.arg(name), type = sqlc.arg(type), base_url = sqlc.arg(base_url),
    credential_id = sqlc.narg(credential_id), timeout_seconds = sqlc.arg(timeout_seconds),
    last_test = NULL -- o teste anterior pode não valer para a nova configuração
WHERE id = sqlc.arg(id)
RETURNING id, name, type, base_url, credential_id, timeout_seconds, last_test, created_at, updated_at;

-- name: SetProviderLastTest :exec
UPDATE ai_providers SET last_test = sqlc.arg(last_test) WHERE id = sqlc.arg(id);

-- name: DeleteProvider :one
DELETE FROM ai_providers WHERE id = sqlc.arg(id) RETURNING credential_id;

-- name: InsertModel :one
INSERT INTO ai_models (
  organization_id, owner_user_id, provider_id, name, display_name, capabilities,
  input_price_per_mtok, output_price_per_mtok, enabled
) VALUES (
  sqlc.arg(organization_id), sqlc.arg(owner_user_id), sqlc.arg(provider_id), sqlc.arg(name),
  sqlc.arg(display_name), sqlc.arg(capabilities),
  sqlc.arg(input_price)::text::numeric, sqlc.arg(output_price)::text::numeric, sqlc.arg(enabled)
)
RETURNING id, provider_id, name, display_name, capabilities,
          input_price_per_mtok::text AS input_price, output_price_per_mtok::text AS output_price,
          enabled, created_at;

-- name: GetModel :one
SELECT id, provider_id, name, display_name, capabilities,
       input_price_per_mtok::text AS input_price, output_price_per_mtok::text AS output_price,
       enabled, created_at
FROM ai_models
WHERE id = sqlc.arg(id);

-- name: ListModels :many
SELECT id, provider_id, name, display_name, capabilities,
       input_price_per_mtok::text AS input_price, output_price_per_mtok::text AS output_price,
       enabled, created_at
FROM ai_models
WHERE (sqlc.narg(provider_id)::uuid IS NULL OR provider_id = sqlc.narg(provider_id)::uuid)
  AND (sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before)::uuid)
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);

-- name: UpdateModel :one
UPDATE ai_models
SET name = sqlc.arg(name), display_name = sqlc.arg(display_name), capabilities = sqlc.arg(capabilities),
    input_price_per_mtok = sqlc.arg(input_price)::text::numeric,
    output_price_per_mtok = sqlc.arg(output_price)::text::numeric,
    enabled = sqlc.arg(enabled)
WHERE id = sqlc.arg(id)
RETURNING id, provider_id, name, display_name, capabilities,
          input_price_per_mtok::text AS input_price, output_price_per_mtok::text AS output_price,
          enabled, created_at;

-- name: DeleteModel :execrows
DELETE FROM ai_models WHERE id = sqlc.arg(id);
