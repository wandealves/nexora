-- +goose Up
CREATE TYPE agent_status AS ENUM ('draft', 'active', 'paused', 'archived');
CREATE TYPE autonomy_level AS ENUM ('assistant', 'assisted', 'controlled_autonomous', 'proactive');

-- A linha de agents é o rascunho editável. O engine só executa agent_versions.
CREATE TABLE agents (
  id                    uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id       uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id         uuid NOT NULL REFERENCES users (id),
  workspace_id          uuid NOT NULL,
  name                  text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  description           text NOT NULL DEFAULT '',
  avatar_url            text,
  role                  text NOT NULL DEFAULT '',
  personality           text NOT NULL DEFAULT '',
  instructions          text NOT NULL,
  objectives            jsonb NOT NULL DEFAULT '[]',
  model_id              uuid NOT NULL,
  fallback_model_id     uuid,
  autonomy_level        autonomy_level NOT NULL DEFAULT 'assistant',
  generation            jsonb NOT NULL DEFAULT '{}',
  limits                jsonb NOT NULL DEFAULT '{}',
  status                agent_status NOT NULL DEFAULT 'draft',
  current_version_id    uuid,
  draft_revision        integer NOT NULL DEFAULT 1,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, organization_id),
  FOREIGN KEY (workspace_id, organization_id) REFERENCES workspaces (id, organization_id),
  FOREIGN KEY (model_id, organization_id) REFERENCES ai_models (id, organization_id),
  FOREIGN KEY (fallback_model_id, organization_id) REFERENCES ai_models (id, organization_id)
);
CREATE INDEX agents_org_owner_idx ON agents (organization_id, owner_user_id, created_at DESC);
CREATE INDEX agents_workspace_idx ON agents (organization_id, workspace_id);

-- Snapshot imutável publicado (instruções, modelo, ferramentas, limites).
CREATE TABLE agent_versions (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  agent_id         uuid NOT NULL,
  version          integer NOT NULL CHECK (version >= 1),
  snapshot         jsonb NOT NULL,
  notes            text NOT NULL DEFAULT '',
  published_at     timestamptz NOT NULL DEFAULT now(),
  created_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, organization_id),
  UNIQUE (agent_id, version),
  FOREIGN KEY (agent_id, organization_id) REFERENCES agents (id, organization_id) ON DELETE CASCADE
);

ALTER TABLE agents
  ADD CONSTRAINT agents_current_version_fk
  FOREIGN KEY (current_version_id, organization_id) REFERENCES agent_versions (id, organization_id);

-- Ferramentas habilitadas no rascunho (copiadas para o snapshot ao publicar).
CREATE TABLE agent_tools (
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  agent_id         uuid NOT NULL,
  tool_name        text NOT NULL CHECK (tool_name ~ '^[a-z][a-z0-9_]{1,63}$'),
  config           jsonb NOT NULL DEFAULT '{}',
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (agent_id, tool_name),
  FOREIGN KEY (agent_id, organization_id) REFERENCES agents (id, organization_id) ON DELETE CASCADE
);

-- Versões publicadas não mudam.
-- +goose StatementBegin
CREATE FUNCTION agent_versions_immutable() RETURNS trigger
  LANGUAGE plpgsql
  AS $$
BEGIN
  RAISE EXCEPTION 'agent_versions é imutável';
END
$$;
-- +goose StatementEnd
CREATE TRIGGER agent_versions_no_update BEFORE UPDATE ON agent_versions
  FOR EACH ROW EXECUTE FUNCTION agent_versions_immutable();

CREATE TRIGGER agents_updated_at BEFORE UPDATE ON agents FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER agent_tools_updated_at BEFORE UPDATE ON agent_tools FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down
DROP TABLE IF EXISTS agent_tools;
ALTER TABLE IF EXISTS agents DROP CONSTRAINT IF EXISTS agents_current_version_fk;
DROP TABLE IF EXISTS agent_versions;
DROP FUNCTION IF EXISTS agent_versions_immutable();
DROP TABLE IF EXISTS agents;
DROP TYPE IF EXISTS autonomy_level;
DROP TYPE IF EXISTS agent_status;
