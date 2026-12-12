import { useState } from 'react'

import { AuthPage } from '../features/auth/AuthPage'
import { AuthProvider } from '../features/auth/AuthProvider'
import { useAuth, type Session } from '../features/auth/AuthContext'
import { AgentsPage } from '../features/agents/AgentsPage'
import { ConversationsPage } from '../features/conversations/ConversationsPage'
import { ProvidersPage } from '../features/providers/ProvidersPage'

type View = 'home' | 'conversations' | 'agents' | 'providers'

function Shell() {
  const auth = useAuth()
  const [view, setView] = useState<View>('home')

  if (auth.status === 'loading') return <p className="shell">Carregando…</p>

  return (
    <main className="shell">
      <header className="card-header">
        <div>
          <h1>Nexora</h1>
          <p className="tagline">Build. Connect. Automate.</p>
        </div>
        {auth.status === 'authenticated' && (
          <nav className="actions" aria-label="Principal">
            <button type="button" className="secondary" aria-current={view === 'home'} onClick={() => setView('home')}>
              Início
            </button>
            <button
              type="button"
              className="secondary"
              aria-current={view === 'conversations'}
              onClick={() => setView('conversations')}
            >
              Conversas
            </button>
            <button type="button" className="secondary" aria-current={view === 'agents'} onClick={() => setView('agents')}>
              Agentes
            </button>
            <button
              type="button"
              className="secondary"
              aria-current={view === 'providers'}
              onClick={() => setView('providers')}
            >
              Provedores
            </button>
          </nav>
        )}
      </header>
      {auth.status === 'anonymous' ? (
        <AuthPage />
      ) : view === 'conversations' ? (
        <ConversationsPage onGoToAgents={() => setView('agents')} />
      ) : view === 'agents' ? (
        <AgentsPage onGoToProviders={() => setView('providers')} />
      ) : view === 'providers' ? (
        <ProvidersPage />
      ) : (
        <Home session={auth.session} onLogout={auth.logout} />
      )}
    </main>
  )
}

function Home({ session, onLogout }: { session: Session; onLogout: () => Promise<void> }) {
  return (
    <section className="card">
      <p>
        Olá, <strong>{session.user.name}</strong>
      </p>
      <p>
        Organização: <strong>{session.organization.name}</strong>
      </p>
      <button type="button" onClick={() => void onLogout()}>
        Sair
      </button>
    </section>
  )
}

export function App() {
  return (
    <AuthProvider>
      <Shell />
    </AuthProvider>
  )
}
