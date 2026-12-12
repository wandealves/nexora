import type { components } from './api-types'
import { apiFetch } from './http'

export type Approval = components['schemas']['Approval']
export type ApprovalStatus = components['schemas']['ApprovalStatus']
export type ApprovalList = components['schemas']['ApprovalList']

/** Pedidos do usuário (os mais novos primeiro) e quantos estão pendentes. */
export const listApprovals = (status: ApprovalStatus = 'pending') =>
  apiFetch<ApprovalList>(`/api/v1/approvals?status=${status}`)

export const getApproval = (id: string) => apiFetch<Approval>(`/api/v1/approvals/${id}`)

export const approve = (id: string) => apiFetch<Approval>(`/api/v1/approvals/${id}/approve`, { method: 'POST' })

export const reject = (id: string, reason: string) =>
  apiFetch<Approval>(`/api/v1/approvals/${id}/reject`, {
    method: 'POST',
    body: JSON.stringify(reason.trim() ? { reason: reason.trim() } : {}),
  })

/** Evento da janela disparado depois de cada decisão (atualiza o contador da navegação). */
export const APPROVALS_CHANGED = 'nexora:approvals-changed'
