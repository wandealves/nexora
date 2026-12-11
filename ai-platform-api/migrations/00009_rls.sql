-- +goose Up
-- Row Level Security como segunda camada de isolamento (seção 3.5 do
-- documento de produto). A aplicação define, em cada transação:
--   SET LOCAL app.organization_id = '<org>';  SET LOCAL app.user_id = '<user>';
-- FORCE faz a política valer também para o dono da tabela (proteção contra
-- conectar a aplicação com a role errada).

-- Tabelas de dados do usuário: organização E dono.
-- +goose StatementBegin
DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
    'credentials', 'ai_providers', 'ai_models',
    'agents', 'agent_versions', 'agent_tools',
    'conversations', 'messages',
    'tasks', 'task_executions', 'execution_steps', 'tool_executions',
    'checkpoints', 'usage_records', 'memories'
  ] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format(
      'CREATE POLICY tenant_owner ON %I FOR ALL
         USING (organization_id = app_org_id() AND owner_user_id = app_user_id())
         WITH CHECK (organization_id = app_org_id() AND owner_user_id = app_user_id())', t);
  END LOOP;
END
$$;
-- +goose StatementEnd

-- Tabelas de identidade (organizations, memberships, workspaces, users,
-- refresh_tokens) não usam FORCE: as funções de autenticação abaixo rodam
-- como dono da tabela e precisam operar antes de haver tenant na sessão.
-- As roles da aplicação não são donas, então o RLS continua valendo para elas.

-- Tabelas organizacionais: só a organização.
ALTER TABLE organizations ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON organizations FOR ALL
  USING (id = app_org_id()) WITH CHECK (id = app_org_id());

ALTER TABLE memberships ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON memberships FOR ALL
  USING (organization_id = app_org_id()) WITH CHECK (organization_id = app_org_id());

ALTER TABLE workspaces ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON workspaces FOR ALL
  USING (organization_id = app_org_id()) WITH CHECK (organization_id = app_org_id());

ALTER TABLE audit_logs ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_logs FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON audit_logs FOR ALL
  USING (organization_id = app_org_id()) WITH CHECK (organization_id = app_org_id());

-- Usuários: o próprio e os membros da mesma organização.
ALTER TABLE users ENABLE ROW LEVEL SECURITY;
CREATE POLICY self_or_same_org ON users FOR SELECT
  USING (
    id = app_user_id()
    OR EXISTS (SELECT 1 FROM memberships m
               WHERE m.user_id = users.id AND m.organization_id = app_org_id())
  );
CREATE POLICY self_update ON users FOR UPDATE
  USING (id = app_user_id()) WITH CHECK (id = app_user_id());

-- Refresh tokens: só do próprio usuário na organização.
ALTER TABLE refresh_tokens ENABLE ROW LEVEL SECURITY;
CREATE POLICY own_tokens ON refresh_tokens FOR ALL
  USING (organization_id = app_org_id() AND user_id = app_user_id())
  WITH CHECK (organization_id = app_org_id() AND user_id = app_user_id());

-- ------------------------------------------------------------ GRANTs
-- nexora_api (backend Go)
GRANT SELECT, UPDATE ON organizations TO nexora_api;
GRANT SELECT, UPDATE ON users TO nexora_api;
GRANT SELECT, INSERT, UPDATE, DELETE ON
  memberships, refresh_tokens, workspaces,
  credentials, ai_providers, ai_models,
  agents, agent_tools,
  conversations, messages, tasks, memories
TO nexora_api;
GRANT SELECT, INSERT ON agent_versions TO nexora_api;
GRANT SELECT, INSERT ON task_executions TO nexora_api;
GRANT UPDATE (status, error_code, error_message, finished_at) ON task_executions TO nexora_api;
GRANT SELECT ON execution_steps, tool_executions, usage_records TO nexora_api;
GRANT SELECT, INSERT ON audit_logs TO nexora_api;

-- nexora_engine (Agent Engine Python)
GRANT SELECT ON agents, agent_versions, agent_tools, ai_providers, ai_models, credentials, conversations TO nexora_engine;
GRANT SELECT, INSERT ON messages TO nexora_engine;
GRANT SELECT, UPDATE ON task_executions TO nexora_engine;
GRANT SELECT, INSERT, UPDATE ON tasks, execution_steps, tool_executions TO nexora_engine;
GRANT SELECT, INSERT, DELETE ON checkpoints TO nexora_engine;
GRANT SELECT, INSERT ON usage_records, audit_logs TO nexora_engine;
GRANT SELECT, INSERT, UPDATE, DELETE ON memories TO nexora_engine;
GRANT SELECT, INSERT, DELETE ON engine_processed_commands TO nexora_engine;

-- ------------------------------------------------ Funções de autenticação
-- Login, registro e refresh acontecem antes de existir um tenant na sessão.
-- Em vez de desligar o RLS, estas funções SECURITY DEFINER fazem só a
-- operação necessária, e apenas nexora_api pode executá-las.

-- +goose StatementBegin
CREATE FUNCTION auth_find_user_by_email(p_email citext)
RETURNS TABLE (user_id uuid, password_hash text, disabled boolean, organization_id uuid, role member_role)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
AS $$
  SELECT u.id, u.password_hash, u.disabled_at IS NOT NULL, m.organization_id, m.role
  FROM users u
  LEFT JOIN LATERAL (
    SELECT organization_id, role FROM memberships
    WHERE user_id = u.id AND blocked_at IS NULL
    ORDER BY created_at
    LIMIT 1
  ) m ON true
  WHERE u.email = p_email
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION auth_register(
  p_name text, p_email citext, p_password_hash text, p_org_name text, p_org_slug text
)
RETURNS TABLE (user_id uuid, organization_id uuid, workspace_id uuid)
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp
AS $$
DECLARE
  v_user uuid;
  v_org uuid;
  v_ws uuid;
BEGIN
  INSERT INTO users (name, email, password_hash) VALUES (p_name, p_email, p_password_hash)
    RETURNING id INTO v_user;
  INSERT INTO organizations (name, slug) VALUES (p_org_name, p_org_slug)
    RETURNING id INTO v_org;
  INSERT INTO memberships (organization_id, user_id, role) VALUES (v_org, v_user, 'organization_owner');
  INSERT INTO workspaces (organization_id, owner_user_id, name, is_default)
    VALUES (v_org, v_user, 'Default', true)
    RETURNING id INTO v_ws;
  RETURN QUERY SELECT v_user, v_org, v_ws;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION auth_find_refresh_token(p_token_hash bytea)
RETURNS TABLE (
  id uuid, organization_id uuid, user_id uuid, family_id uuid,
  expires_at timestamptz, replaced_by uuid, revoked_at timestamptz
)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
AS $$
  SELECT id, organization_id, user_id, family_id, expires_at, replaced_by, revoked_at
  FROM refresh_tokens WHERE token_hash = p_token_hash
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION auth_find_user_by_email(citext) FROM PUBLIC;
REVOKE ALL ON FUNCTION auth_register(text, citext, text, text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION auth_find_refresh_token(bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION auth_find_user_by_email(citext) TO nexora_api;
GRANT EXECUTE ON FUNCTION auth_register(text, citext, text, text, text) TO nexora_api;
GRANT EXECUTE ON FUNCTION auth_find_refresh_token(bytea) TO nexora_api;

-- +goose Down
DROP FUNCTION IF EXISTS auth_find_refresh_token(bytea);
DROP FUNCTION IF EXISTS auth_register(text, citext, text, text, text);
DROP FUNCTION IF EXISTS auth_find_user_by_email(citext);

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM nexora_api, nexora_engine;

-- +goose StatementBegin
DO $$
DECLARE
  r record;
BEGIN
  FOR r IN SELECT schemaname, tablename, policyname FROM pg_policies WHERE schemaname = 'public' LOOP
    EXECUTE format('DROP POLICY %I ON %I.%I', r.policyname, r.schemaname, r.tablename);
  END LOOP;
  FOR r IN SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
           WHERE n.nspname = 'public' AND c.relkind = 'r' AND c.relrowsecurity LOOP
    EXECUTE format('ALTER TABLE %I NO FORCE ROW LEVEL SECURITY', r.relname);
    EXECUTE format('ALTER TABLE %I DISABLE ROW LEVEL SECURITY', r.relname);
  END LOOP;
END
$$;
-- +goose StatementEnd
