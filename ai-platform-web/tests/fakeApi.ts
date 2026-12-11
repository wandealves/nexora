import { vi } from 'vitest'

export const session = {
  token_type: 'Bearer',
  expires_in: 900,
  role: 'organization_owner',
  user: { id: 'u1', name: 'Ana', email: 'ana@exemplo.com', created_at: '2026-12-11T00:00:00Z' },
  organization: { id: 'o1', name: 'Empresa da Ana', slug: 'empresa-da-ana-abc123', created_at: '2026-12-11T00:00:00Z' },
}

export const json = (status: number, body?: unknown) =>
  new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })

type Route = (req: Request) => Response | Promise<Response>

/** Substitui o fetch global roteando por "MÉTODO caminho". */
export function fakeFetch(routes: Record<string, Route>) {
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const req = new Request(new URL(String(input), 'http://localhost'), init)
    const key = `${req.method} ${new URL(req.url).pathname}`
    const route = routes[key]
    if (!route) throw new Error(`rota não simulada: ${key}`)
    return route(req)
  })
  vi.stubGlobal('fetch', fn)
  return fn
}

export const callsTo = (fn: ReturnType<typeof fakeFetch>, key: string) =>
  fn.mock.calls.filter(([input, init]) => `${init?.method ?? 'GET'} ${String(input)}` === key).length
