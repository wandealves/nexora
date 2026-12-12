-- +goose Up
-- Fatia 5: limite mensal de gasto por organização, Runs de tarefa no
-- dispatcher e índice para o último Run de cada tarefa.

-- Vazio = sem limite. Editável só pelo dono da organização (regra no Go).
ALTER TABLE organizations
  ADD COLUMN monthly_budget_usd numeric(14, 2) CHECK (monthly_budget_usd >= 0);

-- O RLS de usage_records mostra só o consumo do próprio usuário, mas o
-- limite vale para a organização inteira. Esta função devolve apenas o
-- limite e o total do mês corrente (UTC) da organização da sessão.
-- +goose StatementBegin
CREATE FUNCTION org_month_spend()
RETURNS TABLE (budget numeric, spent numeric)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
AS $$
  SELECT o.monthly_budget_usd,
         coalesce((SELECT sum(u.cost_usd) FROM usage_records u
                   WHERE u.organization_id = o.id
                     AND u.created_at >= date_trunc('month', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
                  0)
  FROM organizations o
  WHERE o.id = app_org_id()
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION org_month_spend() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION org_month_spend() TO nexora_api, nexora_engine;

-- O dispatcher passa a tratar Runs de tarefa: devolve também task_id.
DROP FUNCTION runs_needing_dispatch(integer);
-- +goose StatementBegin
CREATE FUNCTION runs_needing_dispatch(p_limit integer)
RETURNS TABLE (
  id uuid, organization_id uuid, owner_user_id uuid, conversation_id uuid,
  task_id uuid, agent_version_id uuid, status run_status, action text
)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp
AS $$
  SELECT t.id, t.organization_id, t.owner_user_id, t.conversation_id, t.task_id,
         t.agent_version_id, t.status,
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

-- No máximo um Run ativo por tarefa (Cancelar e reexecução ficam simples).
CREATE UNIQUE INDEX task_executions_one_active_per_task
  ON task_executions (task_id)
  WHERE task_id IS NOT NULL AND status IN ('queued', 'running', 'waiting_for_approval', 'waiting_for_input');

-- +goose Down
DROP INDEX IF EXISTS task_executions_one_active_per_task;
DROP FUNCTION IF EXISTS runs_needing_dispatch(integer);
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
DROP FUNCTION IF EXISTS org_month_spend();
ALTER TABLE organizations DROP COLUMN IF EXISTS monthly_budget_usd;
