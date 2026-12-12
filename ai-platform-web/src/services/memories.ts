import type { components } from './api-types'
import { apiFetch } from './http'
import { all } from './providers'

export type Memory = components['schemas']['Memory']
export type MemoryInput = components['schemas']['MemoryInput']

export const listMemories = (agentId?: string) =>
  all<Memory>(`/api/v1/memories${agentId ? `?agent_id=${encodeURIComponent(agentId)}` : ''}`)

/** Busca por significado: as mais parecidas primeiro, com score. */
export const searchMemories = (q: string) =>
  apiFetch<{ items: Memory[] }>(`/api/v1/memories?limit=20&q=${encodeURIComponent(q)}`).then((p) => p.items)

export const createMemory = (input: MemoryInput) =>
  apiFetch<Memory>('/api/v1/memories', { method: 'POST', body: JSON.stringify(input) })

export const deleteMemory = (id: string) => apiFetch<void>(`/api/v1/memories/${id}`, { method: 'DELETE' })
