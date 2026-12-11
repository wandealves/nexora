import type { components } from './api-types'

export type HealthStatus = components['schemas']['HealthStatus']
export type Problem = components['schemas']['Problem']

/** Consulta o /health do backend Go (via proxy do Vite ou do nginx). */
export async function getHealth(signal?: AbortSignal): Promise<HealthStatus> {
  const resp = await fetch('/health', { signal })
  if (!resp.ok) throw new Error(`health respondeu ${resp.status}`)
  return (await resp.json()) as HealthStatus
}
