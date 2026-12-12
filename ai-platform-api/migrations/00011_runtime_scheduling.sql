-- +goose Up
-- Reagendamento de execuções pelo Go (spec do engine, seção 12.2).
-- last_published_at: última publicação do comando run.start; o Go grava ao
-- criar o Run e a cada nova publicação. publish_attempts conta as
-- republicações de um Run que nunca começou.
ALTER TABLE task_executions
  ADD COLUMN publish_attempts  integer NOT NULL DEFAULT 0,
  ADD COLUMN last_published_at timestamptz;

CREATE INDEX task_executions_dispatch_idx ON task_executions (status, last_published_at)
  WHERE status IN ('queued', 'running');

GRANT UPDATE (publish_attempts, last_published_at) ON task_executions TO nexora_api;

-- Com RLS, nenhum serviço enxerga execuções de todas as organizações. Esta
-- função devolve só o necessário para o dispatcher agir em cada Run (os
-- dados de tenant servem para abrir a transação com RLS e assinar um
-- context token novo), e apenas nexora_api pode executá-la.
--
-- action:
--   publish          Run 'queued' sem início há 15 s, ou 'running' com lease vencido
--   timeout          prazo (deadline) passou
--   resume_limit     'running' com lease vencido e 2 retomadas já usadas
--   dispatch_failed  'queued' republicado 5 vezes sem nenhum worker começar
-- +goose StatementBegin
CREATE FUNCTION runs_needing_dispatch(p_limit integer)
RETURNS TABLE (
  id uuid, organization_id uuid, owner_user_id uuid, conversation_id uuid,
  agent_version_id uuid, status run_status, action text
)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
AS $$
  SELECT t.id, t.organization_id, t.owner_user_id, t.conversation_id, t.agent_version_id, t.status,
         CASE
           WHEN t.deadline IS NOT NULL AND t.deadline < now() THEN 'timeout'
           WHEN t.status = 'running' AND t.resume_count >= 2 THEN 'resume_limit'
           WHEN t.status = 'queued' AND t.publish_attempts >= 5 THEN 'dispatch_failed'
           ELSE 'publish'
         END
  FROM task_executions t
  WHERE (t.status = 'queued'
         AND (t.last_published_at IS NULL OR t.last_published_at < now() - interval '15 seconds'))
     OR (t.status = 'running'
         AND t.lease_until < now()
         AND (t.last_published_at IS NULL OR t.last_published_at < now() - interval '15 seconds'))
     OR (t.status IN ('queued', 'running') AND t.deadline < now())
  ORDER BY t.created_at
  LIMIT least(greatest(p_limit, 1), 500)
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION runs_needing_dispatch(integer) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION runs_needing_dispatch(integer) TO nexora_api;

-- +goose Down
DROP FUNCTION IF EXISTS runs_needing_dispatch(integer);
REVOKE UPDATE (publish_attempts, last_published_at) ON task_executions FROM nexora_api;
DROP INDEX IF EXISTS task_executions_dispatch_idx;
ALTER TABLE task_executions
  DROP COLUMN IF EXISTS last_published_at,
  DROP COLUMN IF EXISTS publish_attempts;
