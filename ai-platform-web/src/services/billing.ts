import type { components } from './api-types'
import { apiFetch } from './http'

export type UsageSummary = components['schemas']['UsageSummary']
export type UsageItem = components['schemas']['UsageItem']
export type Organization = components['schemas']['Organization']
export type GroupBy = UsageSummary['group_by']

export const getUsage = (from: string, to: string, groupBy: GroupBy) =>
  apiFetch<UsageSummary>(`/api/v1/usage?from=${from}&to=${to}&group_by=${groupBy}`)

export const getOrganization = () => apiFetch<Organization>('/api/v1/organization')

/** null remove o limite. */
export const setMonthlyBudget = (value: string | null) =>
  apiFetch<Organization>('/api/v1/organization', {
    method: 'PATCH',
    body: JSON.stringify({ monthly_budget_usd: value }),
  })
