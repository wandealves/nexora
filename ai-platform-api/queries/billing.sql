-- Consumo e limite mensal. Sob RLS: usage_records mostra só o consumo do
-- próprio usuário; o gasto da organização inteira vem de org_month_spend().

-- name: UsageByAgent :many
SELECT u.agent_id::text AS key, coalesce(max(a.name), '')::text AS label,
       count(DISTINCT u.run_id)::bigint AS runs, sum(u.input_tokens)::bigint AS input_tokens,
       sum(u.output_tokens)::bigint AS output_tokens, sum(u.cost_usd)::text AS cost_usd
FROM usage_records u
LEFT JOIN agents a ON a.id = u.agent_id
WHERE u.created_at >= sqlc.arg(from_ts) AND u.created_at < sqlc.arg(to_ts)
GROUP BY u.agent_id
ORDER BY sum(u.cost_usd) DESC, u.agent_id;

-- name: UsageByModel :many
SELECT u.model AS key, count(DISTINCT u.run_id)::bigint AS runs,
       sum(u.input_tokens)::bigint AS input_tokens, sum(u.output_tokens)::bigint AS output_tokens,
       sum(u.cost_usd)::text AS cost_usd
FROM usage_records u
WHERE u.created_at >= sqlc.arg(from_ts) AND u.created_at < sqlc.arg(to_ts)
GROUP BY u.model
ORDER BY sum(u.cost_usd) DESC, u.model;

-- name: UsageByDay :many
SELECT to_char(u.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD')::text AS key,
       count(DISTINCT u.run_id)::bigint AS runs, sum(u.input_tokens)::bigint AS input_tokens,
       sum(u.output_tokens)::bigint AS output_tokens, sum(u.cost_usd)::text AS cost_usd
FROM usage_records u
WHERE u.created_at >= sqlc.arg(from_ts) AND u.created_at < sqlc.arg(to_ts)
GROUP BY 1
ORDER BY 1;

-- name: GetOrganizationBudget :one
SELECT o.id, o.name, o.slug, o.monthly_budget_usd, o.created_at,
       s.spent::text AS month_spend_usd
FROM organizations o, org_month_spend() s
WHERE o.id = $1;

-- name: SetOrganizationBudget :exec
UPDATE organizations SET monthly_budget_usd = sqlc.narg(budget)::numeric WHERE id = sqlc.arg(id);

-- name: MembershipRole :one
SELECT role FROM memberships WHERE organization_id = sqlc.arg(organization_id) AND user_id = sqlc.arg(user_id);

-- name: UsageTotals :one
SELECT count(DISTINCT u.run_id)::bigint AS runs, coalesce(sum(u.input_tokens), 0)::bigint AS input_tokens,
       coalesce(sum(u.output_tokens), 0)::bigint AS output_tokens,
       coalesce(sum(u.cost_usd), 0)::text AS cost_usd
FROM usage_records u
WHERE u.created_at >= sqlc.arg(from_ts) AND u.created_at < sqlc.arg(to_ts);
