import type { components } from './api-types'
import { apiFetch } from './http'
import { all } from './providers'

export type Agent = components['schemas']['Agent']
export type AgentInput = components['schemas']['AgentInput']
export type AgentStatus = components['schemas']['AgentStatus']
export type AgentTool = components['schemas']['AgentTool']
export type AgentTools = components['schemas']['AgentTools']
export type AgentVersion = components['schemas']['AgentVersion']
export type Tool = components['schemas']['Tool']
export type Workspace = components['schemas']['Workspace']

const json = (body: unknown) => JSON.stringify(body)
// O servidor recusa a gravação (409 stale_revision) se o rascunho mudou desde
// a revisão que o usuário está editando.
const ifMatch = (revision: number) => ({ 'If-Match': `"${revision}"` })

export const listAgents = (status?: AgentStatus) =>
  all<Agent>(`/api/v1/agents${status ? `?status=${status}` : ''}`)

export const getAgent = (id: string) => apiFetch<Agent>(`/api/v1/agents/${id}`)

export const createAgent = (input: AgentInput) =>
  apiFetch<Agent>('/api/v1/agents', { method: 'POST', body: json(input) })

export const updateAgent = (id: string, revision: number, input: AgentInput) =>
  apiFetch<Agent>(`/api/v1/agents/${id}`, { method: 'PUT', body: json(input), headers: ifMatch(revision) })

export const getAgentTools = (id: string) => apiFetch<AgentTools>(`/api/v1/agents/${id}/tools`)

export const setAgentTools = (id: string, revision: number, tools: AgentTool[]) =>
  apiFetch<AgentTools>(`/api/v1/agents/${id}/tools`, { method: 'PUT', body: json({ tools }), headers: ifMatch(revision) })

export const publishAgent = (id: string, notes: string) =>
  apiFetch<AgentVersion>(`/api/v1/agents/${id}/publish`, { method: 'POST', body: json(notes ? { notes } : {}) })

export const listVersions = (id: string) => all<AgentVersion>(`/api/v1/agents/${id}/versions`)

type Transition = 'activate' | 'pause' | 'archive' | 'duplicate'

export const transitionAgent = (id: string, action: Transition) =>
  apiFetch<Agent>(`/api/v1/agents/${id}/${action}`, { method: 'POST' })

export const deleteAgent = (id: string) => apiFetch<void>(`/api/v1/agents/${id}`, { method: 'DELETE' })

export const listTools = () => apiFetch<{ items: Tool[] }>('/api/v1/tools').then((r) => r.items)

export const listWorkspaces = () => all<Workspace>('/api/v1/workspaces')
