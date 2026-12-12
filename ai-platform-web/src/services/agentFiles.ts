import type { components } from './api-types'
import { apiFetch, apiStream } from './http'

export type AgentFile = components['schemas']['AgentFile']
export type AgentFileList = components['schemas']['AgentFileList']
export type AgentFileWritten = components['schemas']['AgentFileWritten']

/** Limite de envio (o mesmo do servidor). */
export const MAX_UPLOAD_BYTES = 10 * 1024 * 1024

const base = (agentId: string) => `/api/v1/agents/${agentId}/files`
const q = (path: string) => `path=${encodeURIComponent(path)}`

export const listAgentFiles = (agentId: string, path = '', recursive = true) =>
  apiFetch<AgentFileList>(`${base(agentId)}?${q(path)}&recursive=${recursive}`)

/** Conteúdo do arquivo (para ver ou baixar). */
export async function readAgentFile(agentId: string, path: string): Promise<Blob> {
  const resp = await apiStream(`${base(agentId)}/content?${q(path)}`)
  return resp.blob()
}

export const uploadAgentFile = (agentId: string, path: string, data: Blob) =>
  apiFetch<AgentFileWritten>(`${base(agentId)}/content?${q(path)}`, {
    method: 'PUT',
    body: data,
    headers: { 'Content-Type': 'application/octet-stream' },
  })

/** Move para a lixeira do agente (.nexora/trash). */
export const deleteAgentFile = (agentId: string, path: string) =>
  apiFetch<void>(`${base(agentId)}?${q(path)}`, { method: 'DELETE' })
