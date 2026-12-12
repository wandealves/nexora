import type { components } from './api-types'
import { ApiError, apiFetch, apiStream } from './http'
import { all } from './providers'
import { readEvents } from './sse'

export type Conversation = components['schemas']['Conversation']
export type Message = components['schemas']['Message']
export type Run = components['schemas']['Run']
export type RunStatus = components['schemas']['RunStatus']
export type SendMessageResult = components['schemas']['SendMessageResult']
export type ConversationEvent = components['schemas']['ConversationEvent']

const json = (body: unknown) => JSON.stringify(body)

export const listConversations = (status?: 'active' | 'archived') =>
  all<Conversation>(`/api/v1/conversations${status ? `?status=${status}` : ''}`)

export const getConversation = (id: string) => apiFetch<Conversation>(`/api/v1/conversations/${id}`)

export const createConversation = (agentId: string, title: string) =>
  apiFetch<Conversation>('/api/v1/conversations', {
    method: 'POST',
    body: json(title ? { agent_id: agentId, title } : { agent_id: agentId }),
  })

export const archiveConversation = (id: string) =>
  apiFetch<Conversation>(`/api/v1/conversations/${id}/archive`, { method: 'POST' })

type Page<T> = { items: T[]; next_cursor?: string | null }

/** Histórico completo em ordem cronológica (cada página vem das mais novas para as mais antigas). */
export async function listMessages(id: string): Promise<Message[]> {
  const pages: Message[][] = []
  let cursor: string | null | undefined
  do {
    const page = await apiFetch<Page<Message>>(
      `/api/v1/conversations/${id}/messages?limit=100${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`,
    )
    pages.unshift(page.items)
    cursor = page.next_cursor
  } while (cursor)
  return pages.flat()
}

/** A mesma Idempotency-Key num reenvio (ex.: após falha de rede) não duplica a mensagem. */
export const sendMessage = (id: string, content: string, idempotencyKey: string) =>
  apiFetch<SendMessageResult>(`/api/v1/conversations/${id}/messages`, {
    method: 'POST',
    body: json({ content }),
    headers: { 'Idempotency-Key': idempotencyKey },
  })

export const stopConversation = (id: string) => apiFetch<Run>(`/api/v1/conversations/${id}/stop`, { method: 'POST' })

export const getRun = (id: string) => apiFetch<Run>(`/api/v1/runs/${id}`)

export const isFinal = (s: RunStatus) => s === 'succeeded' || s === 'failed' || s === 'cancelled' || s === 'timed_out'

export type StreamHandlers = {
  onEvent: (ev: ConversationEvent) => void
  /** A cada (re)conexão: hora de recarregar o que pode ter sido perdido. */
  onOpen?: (reconnected: boolean) => void
  /** Erro definitivo (ex.: conversa não encontrada); não reconecta. */
  onFatal?: (err: ApiError) => void
}

const sleep = (ms: number, signal: AbortSignal) =>
  new Promise<void>((resolve) => {
    const t = setTimeout(resolve, ms)
    signal.addEventListener('abort', () => (clearTimeout(t), resolve()), { once: true })
  })

/**
 * Assina o stream de eventos da conversa até o signal abortar. Reconecta com
 * espera crescente, enviando Last-Event-ID para retomar de onde parou.
 */
export async function subscribe(id: string, handlers: StreamHandlers, signal: AbortSignal, retryBaseMs = 1000) {
  let last: string | undefined
  let attempt = 0
  let opened = false
  while (!signal.aborted) {
    try {
      const resp = await apiStream(`/api/v1/conversations/${id}/events`, {
        headers: last ? { 'Last-Event-ID': last } : {},
        signal,
      })
      handlers.onOpen?.(opened)
      opened = true
      attempt = 0
      if (!resp.body) throw new Error('stream sem corpo')
      for await (const msg of readEvents(resp.body, signal)) {
        if (msg.id) last = msg.id
        try {
          handlers.onEvent(JSON.parse(msg.data) as ConversationEvent)
        } catch {
          // evento malformado: ignora e segue
        }
      }
    } catch (err) {
      if (signal.aborted) return
      if (err instanceof ApiError && err.status >= 400 && err.status < 500) {
        handlers.onFatal?.(err)
        return
      }
    }
    await sleep(Math.min(retryBaseMs * 2 ** attempt, 10 * retryBaseMs), signal)
    attempt++
  }
}
