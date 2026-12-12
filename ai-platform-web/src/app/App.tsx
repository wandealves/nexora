import { useState } from 'react'

import { AuthPage } from '../features/auth/AuthPage'
import { AuthProvider } from '../features/auth/AuthProvider'
import { useAuth, type Session } from '../features/auth/AuthContext'
import { AgentsPage } from '../features/agents/AgentsPage'
import { ConversationsPage } from '../features/conversations/ConversationsPage'
import { MemoriesPage } from '../features/memories/MemoriesPage'
import { ProvidersPage } from '../features/providers/ProvidersPage'
import { TasksPage } from '../features/tasks/TasksPage'
import { UsagePage } from '../features/usage/UsagePage'

type View = 'home' | 'conversations' | 'tasks' | 'agents' | 'memories' | 'providers' | 'usage'

const nav: { view: View; label: string }[] = [
  { view: 'home', label: 'Início' },
  { view: 'conversations', label: 'Conversas' },
  { view: 'tasks', label: 'Tarefas' },
  { view: 'agents', label: 'Agentes' },
  { view: 'memories', label: 'Memórias' },
  { view: 'providers', label: 'Provedores' },
  { view: 'usage', label: 'Consumo' },
]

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
            {nav.map((n) => (
              <button
                key={n.view}
                type="button"
                className="secondary"
                aria-current={view === n.view}
                onClick={() => setView(n.view)}
              >
                {n.label}
              </button>
            ))}
          </nav>
        )}
      </header>
      {auth.status === 'anonymous' ? (
        <AuthPage />
      ) : view === 'conversations' ? (
        <ConversationsPage onGoToAgents={() => setView('agents')} />
      ) : view === 'tasks' ? (
        <TasksPage onGoToAgents={() => setView('agents')} />
      ) : view === 'memories' ? (
        <MemoriesPage />
      ) : view === 'usage' ? (
        <UsageView />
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

function UsageView() {
  const auth = useAuth()
  return <UsagePage isOwner={auth.status === 'authenticated' && auth.session.role === 'organization_owner'} />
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
