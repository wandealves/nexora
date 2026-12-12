import { useCallback, useEffect, useState } from 'react'

import { AuthPage } from '../features/auth/AuthPage'
import { AuthProvider } from '../features/auth/AuthProvider'
import { useAuth, type Session } from '../features/auth/AuthContext'
import { AgentsPage } from '../features/agents/AgentsPage'
import { ApprovalsPage } from '../features/approvals/ApprovalsPage'
import { ConversationsPage } from '../features/conversations/ConversationsPage'
import { MemoriesPage } from '../features/memories/MemoriesPage'
import { ProvidersPage } from '../features/providers/ProvidersPage'
import { TasksPage } from '../features/tasks/TasksPage'
import { UsagePage } from '../features/usage/UsagePage'
import { APPROVALS_CHANGED, listApprovals } from '../services/approvals'

type View = 'home' | 'conversations' | 'tasks' | 'approvals' | 'agents' | 'memories' | 'providers' | 'usage'

const nav: { view: View; label: string }[] = [
  { view: 'home', label: 'Início' },
  { view: 'conversations', label: 'Conversas' },
  { view: 'tasks', label: 'Tarefas' },
  { view: 'approvals', label: 'Aprovações' },
  { view: 'agents', label: 'Agentes' },
  { view: 'memories', label: 'Memórias' },
  { view: 'providers', label: 'Provedores' },
  { view: 'usage', label: 'Consumo' },
]

// De quanto em quanto tempo o contador de aprovações pendentes é atualizado.
const PENDING_POLL_MS = 20_000

/** Quantos pedidos de aprovação esperam pelo usuário. */
function usePendingApprovals(enabled: boolean) {
  const [count, setCount] = useState(0)
  const refresh = useCallback(() => {
    listApprovals('pending').then(
      (r) => setCount(r.pending_count),
      () => {},
    )
  }, [])
  useEffect(() => {
    if (!enabled) return
    refresh()
    const timer = setInterval(refresh, PENDING_POLL_MS)
    window.addEventListener(APPROVALS_CHANGED, refresh)
    return () => {
      clearInterval(timer)
      window.removeEventListener(APPROVALS_CHANGED, refresh)
    }
  }, [enabled, refresh])
  return { count: enabled ? count : 0, refresh }
}

function Shell() {
  const auth = useAuth()
  const [view, setView] = useState<View>('home')
  const pending = usePendingApprovals(auth.status === 'authenticated')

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
                onClick={() => {
                  setView(n.view)
                  if (n.view === 'approvals') pending.refresh()
                }}
              >
                {n.label}
                {n.view === 'approvals' && pending.count > 0 && (
                  <span className="badge" aria-label={`${pending.count} pendente(s)`}>
                    {pending.count}
                  </span>
                )}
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
      ) : view === 'approvals' ? (
        <ApprovalsPage onChanged={pending.refresh} />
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
