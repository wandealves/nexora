-- +goose Up
-- Estados da seção 6 da spec do Agent Engine.
CREATE TYPE run_status AS ENUM (
  'queued', 'running', 'waiting_for_approval', 'waiting_for_input',
  'succeeded', 'failed', 'cancelled', 'timed_out'
);
CREATE TYPE step_type AS ENUM ('model_call', 'tool_call');
CREATE TYPE step_status AS ENUM ('pending', 'running', 'succeeded', 'failed', 'skipped');

CREATE TABLE tasks (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  workspace_id     uuid NOT NULL,
  agent_id         uuid NOT NULL,
  title            text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
  input            text NOT NULL,
  result           text,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, organization_id),
  FOREIGN KEY (workspace_id, organization_id) REFERENCES workspaces (id, organization_id),
  FOREIGN KEY (agent_id, organization_id) REFERENCES agents (id, organization_id)
);
CREATE INDEX tasks_org_owner_idx ON tasks (organization_id, owner_user_id, created_at DESC);

-- Run. O Go cria em 'queued'; o engine conduz as demais transições com
-- compare-and-set (UPDATE ... WHERE status = :esperado).
CREATE TABLE task_executions (
  id                uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id   uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id     uuid NOT NULL REFERENCES users (id),
  task_id           uuid,
  conversation_id   uuid,
  agent_version_id  uuid NOT NULL,
  status            run_status NOT NULL DEFAULT 'queued',
  idempotency_key   text NOT NULL,
  limits            jsonb NOT NULL,
  lease_owner       text,
  lease_until       timestamptz,
  deadline          timestamptz,
  resume_count      integer NOT NULL DEFAULT 0,
  input_tokens      bigint NOT NULL DEFAULT 0,
  output_tokens     bigint NOT NULL DEFAULT 0,
  cost_usd          numeric(14, 6) NOT NULL DEFAULT 0,
  error_code        text,
  error_message     text,
  correlation_id    text NOT NULL,
  created_at        timestamptz NOT NULL DEFAULT now(),
  started_at        timestamptz,
  finished_at       timestamptz,
  updated_at        timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, organization_id),
  UNIQUE (organization_id, idempotency_key),
  CHECK ((task_id IS NULL) <> (conversation_id IS NULL)),
  FOREIGN KEY (task_id, organization_id) REFERENCES tasks (id, organization_id) ON DELETE CASCADE,
  FOREIGN KEY (conversation_id, organization_id) REFERENCES conversations (id, organization_id) ON DELETE CASCADE,
  FOREIGN KEY (agent_version_id, organization_id) REFERENCES agent_versions (id, organization_id)
);
CREATE INDEX task_executions_org_owner_idx ON task_executions (organization_id, owner_user_id, created_at DESC);
CREATE INDEX task_executions_task_idx ON task_executions (organization_id, task_id, created_at DESC) WHERE task_id IS NOT NULL;
CREATE INDEX task_executions_conversation_idx ON task_executions (organization_id, conversation_id, created_at DESC) WHERE conversation_id IS NOT NULL;
-- Reaper: runs em andamento com lease vencido.
CREATE INDEX task_executions_lease_idx ON task_executions (lease_until) WHERE status = 'running';
-- No máximo um run ativo por conversa.
CREATE UNIQUE INDEX task_executions_one_active_per_conversation
  ON task_executions (conversation_id)
  WHERE conversation_id IS NOT NULL AND status IN ('queued', 'running', 'waiting_for_approval', 'waiting_for_input');

ALTER TABLE messages
  ADD CONSTRAINT messages_run_fk
  FOREIGN KEY (run_id, organization_id) REFERENCES task_executions (id, organization_id);

CREATE TABLE execution_steps (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  run_id           uuid NOT NULL,
  seq              integer NOT NULL CHECK (seq >= 1),
  type             step_type NOT NULL,
  status           step_status NOT NULL DEFAULT 'pending',
  model            text,
  tool_name        text,
  error_code       text,
  started_at       timestamptz,
  finished_at      timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, organization_id),
  UNIQUE (run_id, seq),
  FOREIGN KEY (run_id, organization_id) REFERENCES task_executions (id, organization_id) ON DELETE CASCADE
);

CREATE TABLE tool_executions (
  id                  uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id       uuid NOT NULL REFERENCES users (id),
  run_id              uuid NOT NULL,
  step_id             uuid NOT NULL,
  tool_name           text NOT NULL,
  tool_version        text NOT NULL,
  arguments_redacted  jsonb NOT NULL DEFAULT '{}',
  result_summary      text,
  ok                  boolean,
  error_code          text,
  duration_ms         integer,
  created_at          timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (run_id, organization_id) REFERENCES task_executions (id, organization_id) ON DELETE CASCADE,
  FOREIGN KEY (step_id, organization_id) REFERENCES execution_steps (id, organization_id) ON DELETE CASCADE
);
CREATE INDEX tool_executions_run_idx ON tool_executions (organization_id, run_id);

CREATE TABLE checkpoints (
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  run_id           uuid NOT NULL,
  step_seq         integer NOT NULL,
  schema_version   integer NOT NULL,
  state            jsonb NOT NULL,
  created_at       timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (run_id, step_seq),
  FOREIGN KEY (run_id, organization_id) REFERENCES task_executions (id, organization_id) ON DELETE CASCADE
);

-- Consumo bruto por chamada de modelo. Correções são lançamentos
-- compensatórios (nova linha), nunca UPDATE.
CREATE TABLE usage_records (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  run_id           uuid NOT NULL,
  step_id          uuid,
  agent_id         uuid NOT NULL,
  provider_id      uuid NOT NULL,
  model            text NOT NULL,
  input_tokens     bigint NOT NULL DEFAULT 0,
  output_tokens    bigint NOT NULL DEFAULT 0,
  cost_usd         numeric(14, 6) NOT NULL DEFAULT 0,
  estimated        boolean NOT NULL DEFAULT false,
  compensates_id   uuid REFERENCES usage_records (id),
  created_at       timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (run_id, organization_id) REFERENCES task_executions (id, organization_id) ON DELETE CASCADE
);
CREATE INDEX usage_records_org_owner_idx ON usage_records (organization_id, owner_user_id, created_at);
CREATE INDEX usage_records_agent_idx ON usage_records (organization_id, agent_id, created_at);

-- Deduplicação de comandos reentregues pelo RabbitMQ. Uso interno do engine,
-- sem dados de tenant.
CREATE TABLE engine_processed_commands (
  command_id    uuid PRIMARY KEY,
  processed_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TRIGGER tasks_updated_at BEFORE UPDATE ON tasks FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER task_executions_updated_at BEFORE UPDATE ON task_executions FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down
DROP TABLE IF EXISTS engine_processed_commands;
DROP TABLE IF EXISTS usage_records;
DROP TABLE IF EXISTS checkpoints;
DROP TABLE IF EXISTS tool_executions;
DROP TABLE IF EXISTS execution_steps;
ALTER TABLE IF EXISTS messages DROP CONSTRAINT IF EXISTS messages_run_fk;
DROP TABLE IF EXISTS task_executions;
DROP TABLE IF EXISTS tasks;
DROP TYPE IF EXISTS step_status;
DROP TYPE IF EXISTS step_type;
DROP TYPE IF EXISTS run_status;
