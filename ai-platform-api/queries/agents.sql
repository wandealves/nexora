-- Agentes, ferramentas e versões publicadas. Rodam sob RLS (db.WithTenant).

-- name: InsertAgent :one
INSERT INTO agents (
  organization_id, owner_user_id, workspace_id, name, description, avatar_url, role,
  personality, instructions, objectives, model_id, fallback_model_id, autonomy_level,
  generation, limits
) VALUES (
  sqlc.arg(organization_id), sqlc.arg(owner_user_id), sqlc.arg(workspace_id), sqlc.arg(name),
  sqlc.arg(description), sqlc.narg(avatar_url), sqlc.arg(role), sqlc.arg(personality),
  sqlc.arg(instructions), sqlc.arg(objectives), sqlc.arg(model_id), sqlc.narg(fallback_model_id),
  sqlc.arg(autonomy_level), sqlc.arg(generation), sqlc.arg(limits)
)
RETURNING id;

-- name: GetAgent :one
SELECT a.id, a.workspace_id, a.name, a.description, a.avatar_url, a.role, a.personality,
       a.instructions, a.objectives, a.model_id, a.fallback_model_id, a.autonomy_level,
       a.generation, a.limits, a.status, a.current_version_id, a.draft_revision,
       a.created_at, a.updated_at,
       v.version AS published_version, v.draft_revision AS published_revision
FROM agents a
LEFT JOIN agent_versions v ON v.id = a.current_version_id
WHERE a.id = sqlc.arg(id);

-- name: LockAgent :one
-- Serializa gravações no mesmo agente (edição, ferramentas, publicação).
SELECT id, status, draft_revision, current_version_id
FROM agents
WHERE id = sqlc.arg(id)
FOR UPDATE;

-- name: ListAgents :many
SELECT a.id, a.workspace_id, a.name, a.description, a.avatar_url, a.role, a.personality,
       a.instructions, a.objectives, a.model_id, a.fallback_model_id, a.autonomy_level,
       a.generation, a.limits, a.status, a.current_version_id, a.draft_revision,
       a.created_at, a.updated_at,
       v.version AS published_version, v.draft_revision AS published_revision
FROM agents a
LEFT JOIN agent_versions v ON v.id = a.current_version_id
WHERE (sqlc.narg(status)::agent_status IS NULL OR a.status = sqlc.narg(status)::agent_status)
  AND (sqlc.narg(workspace_id)::uuid IS NULL OR a.workspace_id = sqlc.narg(workspace_id)::uuid)
  AND (sqlc.narg(before)::uuid IS NULL OR a.id < sqlc.narg(before)::uuid)
ORDER BY a.id DESC
LIMIT sqlc.arg(row_limit);

-- name: UpdateAgentDraft :exec
UPDATE agents
SET workspace_id = sqlc.arg(workspace_id), name = sqlc.arg(name), description = sqlc.arg(description),
    avatar_url = sqlc.narg(avatar_url), role = sqlc.arg(role), personality = sqlc.arg(personality),
    instructions = sqlc.arg(instructions), objectives = sqlc.arg(objectives),
    model_id = sqlc.arg(model_id), fallback_model_id = sqlc.narg(fallback_model_id),
    autonomy_level = sqlc.arg(autonomy_level), generation = sqlc.arg(generation),
    limits = sqlc.arg(limits), draft_revision = draft_revision + 1
WHERE id = sqlc.arg(id);

-- name: BumpAgentRevision :exec
UPDATE agents SET draft_revision = draft_revision + 1 WHERE id = sqlc.arg(id);

-- name: SetAgentStatus :exec
UPDATE agents SET status = sqlc.arg(status) WHERE id = sqlc.arg(id);

-- name: SetAgentCurrentVersion :exec
UPDATE agents SET current_version_id = sqlc.arg(version_id) WHERE id = sqlc.arg(id);

-- name: DeleteAgent :exec
DELETE FROM agents WHERE id = sqlc.arg(id);

-- name: ListAgentTools :many
SELECT tool_name, config FROM agent_tools WHERE agent_id = sqlc.arg(agent_id) ORDER BY tool_name;

-- name: DeleteAgentTools :exec
DELETE FROM agent_tools WHERE agent_id = sqlc.arg(agent_id);

-- name: InsertAgentTool :exec
INSERT INTO agent_tools (organization_id, owner_user_id, agent_id, tool_name, config)
VALUES (sqlc.arg(organization_id), sqlc.arg(owner_user_id), sqlc.arg(agent_id), sqlc.arg(tool_name), sqlc.arg(config));

-- name: NextAgentVersion :one
SELECT (COALESCE(max(version), 0) + 1)::integer FROM agent_versions WHERE agent_id = sqlc.arg(agent_id);

-- name: InsertAgentVersion :one
INSERT INTO agent_versions (
  organization_id, owner_user_id, agent_id, version, snapshot, notes,
  model_id, fallback_model_id, draft_revision
) VALUES (
  sqlc.arg(organization_id), sqlc.arg(owner_user_id), sqlc.arg(agent_id), sqlc.arg(version),
  sqlc.arg(snapshot), sqlc.arg(notes), sqlc.arg(model_id), sqlc.narg(fallback_model_id),
  sqlc.arg(draft_revision)
)
RETURNING id, agent_id, version, snapshot, notes, published_at;

-- name: ListAgentVersions :many
SELECT id, agent_id, version, snapshot, notes, published_at
FROM agent_versions
WHERE agent_id = sqlc.arg(agent_id)
  AND (sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before)::uuid)
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);
