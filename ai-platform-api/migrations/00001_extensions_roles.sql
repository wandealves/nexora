-- +goose Up
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS citext;

-- Roles da aplicação. São de cluster: a senha e o LOGIN são definidos fora das
-- migrações (infrastructure/database/init ou provisionamento). Nenhuma tem
-- BYPASSRLS nem é dona de tabelas, então o RLS sempre se aplica a elas.
-- +goose StatementBegin
-- Duas sessões migrando bancos diferentes do mesmo cluster ao mesmo tempo
-- (ex.: testes em paralelo) podem tentar criar a mesma role: a que perder a
-- corrida recebe unique_violation, e a role já existir é o resultado desejado.
DO $$
DECLARE
  r text;
BEGIN
  FOREACH r IN ARRAY ARRAY['nexora_api', 'nexora_engine'] LOOP
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = r) THEN
      BEGIN
        EXECUTE format('CREATE ROLE %I NOLOGIN NOBYPASSRLS', r);
      EXCEPTION WHEN duplicate_object OR unique_violation THEN
        NULL;
      END;
    END IF;
  END LOOP;
END
$$;
-- +goose StatementEnd

GRANT USAGE ON SCHEMA public TO nexora_api, nexora_engine;

-- Tenant e usuário da transação atual, definidos com SET LOCAL pela aplicação.
-- Sem valor definido, retornam NULL e nenhuma política de RLS casa.
CREATE FUNCTION app_org_id() RETURNS uuid
  LANGUAGE sql STABLE
  AS $$ SELECT NULLIF(current_setting('app.organization_id', true), '')::uuid $$;

CREATE FUNCTION app_user_id() RETURNS uuid
  LANGUAGE sql STABLE
  AS $$ SELECT NULLIF(current_setting('app.user_id', true), '')::uuid $$;

-- +goose StatementBegin
CREATE FUNCTION set_updated_at() RETURNS trigger
  LANGUAGE plpgsql
  AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION IF EXISTS set_updated_at();
DROP FUNCTION IF EXISTS app_user_id();
DROP FUNCTION IF EXISTS app_org_id();
REVOKE USAGE ON SCHEMA public FROM nexora_api, nexora_engine;
-- As roles e as extensões não são removidas: são compartilhadas no cluster.
