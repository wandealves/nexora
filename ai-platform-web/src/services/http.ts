import type { components } from './api-types'

export type AccessToken = components['schemas']['AccessToken']
export type Problem = components['schemas']['Problem']

/** Erro de API com o problem+json do servidor (quando houver). */
export class ApiError extends Error {
  readonly status: number
  readonly problem?: Problem

  constructor(status: number, problem?: Problem) {
    super(problem?.detail ?? problem?.title ?? `HTTP ${status}`)
    this.status = status
    this.problem = problem
  }
}

// O access token fica só em memória: some ao recarregar a página, e a sessão
// é restaurada pelo cookie HttpOnly de refresh (inacessível ao JavaScript).
let accessToken: string | null = null
let onSessionLost: (() => void) | null = null

export function setAccessToken(token: string | null) {
  accessToken = token
}

export function setSessionLostHandler(fn: (() => void) | null) {
  onSessionLost = fn
}

async function parse<T>(resp: Response): Promise<T> {
  if (resp.status === 204) return undefined as T
  const body: unknown = await resp.json().catch(() => undefined)
  if (!resp.ok) throw new ApiError(resp.status, body as Problem | undefined)
  return body as T
}

function send(path: string, init: RequestInit, token: string | null): Promise<Response> {
  const headers = new Headers(init.headers)
  // JSON por padrão; uploads binários mandam o próprio Content-Type.
  if (init.body !== undefined && !headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
  if (token) headers.set('Authorization', `Bearer ${token}`)
  return fetch(path, { ...init, headers, credentials: 'same-origin' })
}

let inflightRefresh: Promise<AccessToken> | null = null

/**
 * Troca o cookie de refresh por um novo access token.
 *
 * O servidor revoga a sessão inteira se o mesmo refresh token for usado duas
 * vezes. Por isso: dentro da aba, chamadas simultâneas compartilham a mesma
 * requisição (single-flight); entre abas, a Web Locks API serializa o
 * refresh, e cada aba usa o cookie já atualizado pela anterior.
 */
export function refreshSession(): Promise<AccessToken> {
  inflightRefresh ??= withCrossTabLock(async () => {
    const token = await parse<AccessToken>(await send('/api/v1/auth/refresh', { method: 'POST' }, null))
    accessToken = token.access_token
    return token
  }).finally(() => {
    inflightRefresh = null
  })
  return inflightRefresh
}

function withCrossTabLock<T>(fn: () => Promise<T>): Promise<T> {
  const locks = typeof navigator !== 'undefined' ? navigator.locks : undefined
  return locks ? locks.request('nexora-refresh', fn) : fn()
}

/**
 * Requisição autenticada. Num 401, renova a sessão uma vez e repete; se a
 * renovação falhar, avisa que a sessão acabou.
 */
export async function apiFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
  return parse<T>(await authed(path, init))
}

/**
 * Como apiFetch, mas devolve a resposta sem ler o corpo (streams SSE). Erros
 * HTTP viram ApiError.
 */
export async function apiStream(path: string, init: RequestInit = {}): Promise<Response> {
  const resp = await authed(path, init)
  if (!resp.ok) await parse(resp)
  return resp
}

async function authed(path: string, init: RequestInit): Promise<Response> {
  const resp = await send(path, init, accessToken)
  if (resp.status !== 401) return resp
  try {
    await refreshSession()
  } catch {
    accessToken = null
    onSessionLost?.()
    return resp
  }
  return send(path, init, accessToken)
}

/** Requisição sem Bearer (login, cadastro, logout). */
export async function publicFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
  return parse<T>(await send(path, init, null))
}
