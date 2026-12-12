-- +goose Up
-- Fatia 6: Approval Center. Uma ferramenta de risco acima do permitido pela
-- autonomia do agente pausa o Run (status waiting_for_approval) até o dono
-- decidir. A aprovação vale só para o payload exato (payload_hash).

CREATE TYPE approval_status AS ENUM ('pending', 'approved', 'rejected', 'expired', 'cancelled');

CREATE TABLE approvals (
  id                 uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id    uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id      uuid NOT NULL REFERENCES users (id),
  run_id             uuid NOT NULL,
  agent_id           uuid NOT NULL,
  conversation_id    uuid,
  task_id            uuid,
  tool_call_id       text NOT NULL CHECK (length(tool_call_id) BETWEEN 1 AND 128),
  tool_name          text NOT NULL,
  tool_version       text NOT NULL,
  risk               text NOT NULL,
  -- Argumentos para quem decide (textos longos cortados, sem segredos).
  arguments_preview  jsonb NOT NULL DEFAULT '{}',
  -- sha256 de ferramenta, versão, argumentos canônicos, Run e chamada.
  payload_hash       text NOT NULL CHECK (payload_hash ~ '^[0-9a-f]{64}$'),
  status             approval_status NOT NULL DEFAULT 'pending',
  reason             text CHECK (length(reason) <= 1000),
  decided_by         uuid REFERENCES users (id),
  decided_at         timestamptz,
  expires_at         timestamptz NOT NULL,
  created_at         timestamptz NOT NULL DEFAULT now(),
  -- Uma decisão por chamada de ferramenta de um Run.
  UNIQUE (run_id, tool_call_id),
  CHECK ((status = 'pending') = (decided_at IS NULL)),
  FOREIGN KEY (run_id, organization_id) REFERENCES task_executions (id, organization_id) ON DELETE CASCADE
);
CREATE INDEX approvals_owner_status_idx ON approvals (organization_id, owner_user_id, status, created_at DESC);
CREATE INDEX approvals_pending_expiry_idx ON approvals (expires_at) WHERE status = 'pending';

ALTER TABLE approvals ENABLE ROW LEVEL SECURITY;
ALTER TABLE approvals FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_owner ON approvals FOR ALL
  USING (organization_id = app_org_id() AND owner_user_id = app_user_id())
  WITH CHECK (organization_id = app_org_id() AND owner_user_id = app_user_id());

-- O engine pede (INSERT) e consulta; a API decide e cancela.
GRANT SELECT, INSERT ON approvals TO nexora_engine;
GRANT SELECT ON approvals TO nexora_api;
GRANT UPDATE (status, reason, decided_by, decided_at) ON approvals TO nexora_api;

-- Desde quando o Run espera uma decisão: o tempo parado não conta no prazo
-- (o Go empurra o deadline ao retomar).
ALTER TABLE task_executions ADD COLUMN waiting_since timestamptz;
GRANT UPDATE (deadline, waiting_since, last_published_at, publish_attempts) ON task_executions TO nexora_api;

-- Aprovações vencidas, de todas as organizações (o dispatcher roda sem
-- tenant). Marca como expired e devolve o Run à fila, para o engine
-- encerrá-lo com approval_expired; o deadline é empurrado pelo tempo parado.
-- +goose StatementBegin
CREATE FUNCTION expire_approvals(p_limit integer)
RETURNS TABLE (approval_id uuid, run_id uuid, organization_id uuid, owner_user_id uuid, conversation_id uuid)
LANGUAGE sql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp
AS $$
  WITH due AS (
    SELECT a.id FROM approvals a
    WHERE a.status = 'pending' AND a.expires_at < now()
    ORDER BY a.expires_at
    LIMIT least(greatest(p_limit, 1), 500)
    FOR UPDATE SKIP LOCKED
  ), expired AS (
    UPDATE approvals a SET status = 'expired', decided_at = now()
    FROM due WHERE a.id = due.id
    RETURNING a.id, a.run_id, a.organization_id, a.owner_user_id, a.conversation_id
  ), requeued AS (
    UPDATE task_executions t SET
      status = 'queued',
      deadline = t.deadline + (now() - coalesce(t.waiting_since, now())),
      waiting_since = NULL,
      last_published_at = NULL,
      publish_attempts = 0
    FROM expired e
    WHERE t.id = e.run_id AND t.status = 'waiting_for_approval'
    RETURNING t.id
  )
  SELECT e.id, e.run_id, e.organization_id, e.owner_user_id, e.conversation_id FROM expired e
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION expire_approvals(integer) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION expire_approvals(integer) TO nexora_api;

-- +goose Down
DROP FUNCTION IF EXISTS expire_approvals(integer);
REVOKE UPDATE (deadline, waiting_since, last_published_at, publish_attempts) ON task_executions FROM nexora_api;
GRANT UPDATE (publish_attempts, last_published_at) ON task_executions TO nexora_api;
ALTER TABLE task_executions DROP COLUMN IF EXISTS waiting_since;
DROP TABLE IF EXISTS approvals;
DROP TYPE IF EXISTS approval_status;
