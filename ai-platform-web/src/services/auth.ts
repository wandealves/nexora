import type { components } from './api-types'
import { apiFetch, publicFetch, refreshSession, setAccessToken, type AccessToken } from './http'

export type RegisterRequest = components['schemas']['RegisterRequest']
export type LoginRequest = components['schemas']['LoginRequest']
export type Me = components['schemas']['Me']

async function open(path: string, body: unknown): Promise<AccessToken> {
  const token = await publicFetch<AccessToken>(path, { method: 'POST', body: JSON.stringify(body) })
  setAccessToken(token.access_token)
  return token
}

export const register = (req: RegisterRequest) => open('/api/v1/auth/register', req)
export const login = (req: LoginRequest) => open('/api/v1/auth/login', req)
export const restoreSession = () => refreshSession()
export const getMe = () => apiFetch<Me>('/api/v1/me')

export async function logout(): Promise<void> {
  try {
    await publicFetch<void>('/api/v1/auth/logout', { method: 'POST' })
  } finally {
    setAccessToken(null)
  }
}
