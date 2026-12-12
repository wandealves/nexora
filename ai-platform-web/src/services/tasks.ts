import type { components } from './api-types'
import type { RunStatus } from './conversations'
import { all } from './providers'
import { apiFetch } from './http'

export type Task = components['schemas']['Task']
export type TaskInput = components['schemas']['TaskInput']
export type Run = components['schemas']['Run']

export const listTasks = (status?: RunStatus) => all<Task>(`/api/v1/tasks${status ? `?status=${status}` : ''}`)

export const getTask = (id: string) => apiFetch<Task>(`/api/v1/tasks/${id}`)

/** A mesma Idempotency-Key num reenvio não cria a tarefa duas vezes. */
export const createTask = (input: TaskInput, idempotencyKey: string) =>
  apiFetch<Task>('/api/v1/tasks', {
    method: 'POST',
    body: JSON.stringify(input),
    headers: { 'Idempotency-Key': idempotencyKey },
  })

export const cancelTask = (id: string) => apiFetch<Task>(`/api/v1/tasks/${id}/cancel`, { method: 'POST' })

export const listTaskExecutions = (id: string) => all<Run>(`/api/v1/tasks/${id}/executions`)

export const statusLabel: Record<RunStatus, string> = {
  queued: 'Na fila',
  running: 'Executando',
  waiting_for_approval: 'Aguardando aprovação',
  waiting_for_input: 'Aguardando informação',
  succeeded: 'Concluída',
  failed: 'Falhou',
  cancelled: 'Cancelada',
  timed_out: 'Tempo esgotado',
}
