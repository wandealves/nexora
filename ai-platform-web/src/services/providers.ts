import type { components } from './api-types'
import { apiFetch } from './http'

export type Provider = components['schemas']['Provider']
export type ProviderInput = components['schemas']['ProviderInput']
export type ProviderType = components['schemas']['ProviderType']
export type ProviderTestResult = components['schemas']['ProviderTestResult']
export type Model = components['schemas']['Model']
export type ModelInput = components['schemas']['ModelInput']

type Page<T> = { items: T[]; next_cursor?: string | null }

const json = (body: unknown) => JSON.stringify(body)

/** Busca todas as páginas (o cadastro de um usuário é pequeno). */
export async function all<T>(path: string): Promise<T[]> {
  const sep = path.includes('?') ? '&' : '?'
  const items: T[] = []
  let cursor: string | null | undefined
  do {
    const page = await apiFetch<Page<T>>(
      `${path}${sep}limit=100${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`,
    )
    items.push(...page.items)
    cursor = page.next_cursor
  } while (cursor)
  return items
}

export const listProviders = () => all<Provider>('/api/v1/providers')

export const createProvider = (input: ProviderInput) =>
  apiFetch<Provider>('/api/v1/providers', { method: 'POST', body: json(input) })

export const updateProvider = (id: string, input: ProviderInput) =>
  apiFetch<Provider>(`/api/v1/providers/${id}`, { method: 'PUT', body: json(input) })

export const deleteProvider = (id: string) => apiFetch<void>(`/api/v1/providers/${id}`, { method: 'DELETE' })

export const testProvider = (id: string) =>
  apiFetch<ProviderTestResult>(`/api/v1/providers/${id}/test`, { method: 'POST' })

export const listAllModels = () => all<Model>('/api/v1/models')

export const listModels = (providerId: string) =>
  all<Model>(`/api/v1/models?provider_id=${encodeURIComponent(providerId)}`)

export const createModel = (input: ModelInput) =>
  apiFetch<Model>('/api/v1/models', { method: 'POST', body: json(input) })

export const updateModel = (id: string, input: ModelInput) =>
  apiFetch<Model>(`/api/v1/models/${id}`, { method: 'PUT', body: json(input) })

export const deleteModel = (id: string) => apiFetch<void>(`/api/v1/models/${id}`, { method: 'DELETE' })

/** Converte um Model de volta em ModelInput (para atualizar um campo). */
export function toModelInput(m: Model): ModelInput {
  return {
    provider_id: m.provider_id,
    name: m.name,
    display_name: m.display_name,
    capabilities: m.capabilities,
    pricing: m.pricing,
    enabled: m.enabled,
  }
}
