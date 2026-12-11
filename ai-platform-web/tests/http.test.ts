import { afterEach, describe, expect, it, vi } from 'vitest'

import { apiFetch, setAccessToken } from '../src/services/http'
import { callsTo, fakeFetch, json, session } from './fakeApi'

afterEach(() => {
  vi.unstubAllGlobals()
  setAccessToken(null)
})

describe('apiFetch', () => {
  it('renova a sessão uma única vez para vários 401 simultâneos e repete as requisições', async () => {
    let refreshes = 0
    const fn = fakeFetch({
      'POST /api/v1/auth/refresh': async () => {
        refreshes++
        await new Promise((r) => setTimeout(r, 10))
        return json(200, { ...session, access_token: 'novo' })
      },
      'GET /api/v1/me': (req) =>
        req.headers.get('Authorization') === 'Bearer novo' ? json(200, { ok: true }) : json(401, { code: 'unauthenticated' }),
    })
    setAccessToken('expirado')

    const results = await Promise.all([apiFetch('/api/v1/me'), apiFetch('/api/v1/me'), apiFetch('/api/v1/me')])

    expect(results).toEqual([{ ok: true }, { ok: true }, { ok: true }])
    expect(refreshes).toBe(1)
    expect(callsTo(fn, 'POST /api/v1/auth/refresh')).toBe(1)
  })

  it('avisa que a sessão acabou quando a renovação falha', async () => {
    fakeFetch({
      'POST /api/v1/auth/refresh': () => json(401, { code: 'invalid_refresh_token' }),
      'GET /api/v1/me': () => json(401, { code: 'unauthenticated', title: 'Unauthorized', status: 401, type: 'about:blank' }),
    })
    const { setSessionLostHandler } = await import('../src/services/http')
    const lost = vi.fn()
    setSessionLostHandler(lost)
    setAccessToken('expirado')

    await expect(apiFetch('/api/v1/me')).rejects.toMatchObject({ status: 401 })
    expect(lost).toHaveBeenCalledOnce()
    setSessionLostHandler(null)
  })
})
