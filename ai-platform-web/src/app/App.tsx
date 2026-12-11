import { useEffect, useState } from 'react'

import { getHealth } from '../services/api-client'

type ApiState = 'checking' | 'online' | 'offline'

const labels: Record<ApiState, string> = {
  checking: 'verificando…',
  online: 'online',
  offline: 'indisponível',
}

export function App() {
  const [api, setApi] = useState<ApiState>('checking')

  useEffect(() => {
    const ctrl = new AbortController()
    getHealth(ctrl.signal)
      .then(() => setApi('online'))
      .catch(() => {
        if (!ctrl.signal.aborted) setApi('offline')
      })
    return () => ctrl.abort()
  }, [])

  return (
    <main className="shell">
      <h1>Nexora</h1>
      <p className="tagline">Build. Connect. Automate.</p>
      <p>
        API: <strong data-state={api}>{labels[api]}</strong>
      </p>
    </main>
  )
}
