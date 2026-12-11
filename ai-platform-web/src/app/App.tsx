import { AuthPage } from '../features/auth/AuthPage'
import { AuthProvider } from '../features/auth/AuthProvider'
import { useAuth } from '../features/auth/AuthContext'

function Shell() {
  const auth = useAuth()

  if (auth.status === 'loading') return <p className="shell">Carregando…</p>

  return (
    <main className="shell">
      <header>
        <h1>Nexora</h1>
        <p className="tagline">Build. Connect. Automate.</p>
      </header>
      {auth.status === 'anonymous' ? (
        <AuthPage />
      ) : (
        <section className="card">
          <p>
            Olá, <strong>{auth.session.user.name}</strong>
          </p>
          <p>
            Organização: <strong>{auth.session.organization.name}</strong>
          </p>
          <button type="button" onClick={() => void auth.logout()}>
            Sair
          </button>
        </section>
      )}
    </main>
  )
}

export function App() {
  return (
    <AuthProvider>
      <Shell />
    </AuthProvider>
  )
}
