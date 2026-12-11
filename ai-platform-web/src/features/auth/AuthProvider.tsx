import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'

import * as auth from '../../services/auth'
import { setSessionLostHandler, type AccessToken } from '../../services/http'
import { AuthContext, type AuthContextValue, type AuthState } from './AuthContext'

const toSession = (t: AccessToken) => ({ user: t.user, organization: t.organization, role: t.role })

export function AuthProvider({ children }: { children: ReactNode }) {
  const [state, setState] = useState<AuthState>({ status: 'loading' })

  useEffect(() => {
    let active = true
    setSessionLostHandler(() => setState({ status: 'anonymous' }))
    // Sem AbortController de propósito: abortar o refresh no meio poderia
    // descartar o Set-Cookie do token novo e fazer a próxima tentativa reusar
    // o antigo (o que revoga a sessão). O single-flight evita a duplicata.
    auth
      .restoreSession()
      .then((t) => active && setState({ status: 'authenticated', session: toSession(t) }))
      .catch(() => active && setState({ status: 'anonymous' }))
    return () => {
      active = false
      setSessionLostHandler(null)
    }
  }, [])

  const login = useCallback<AuthContextValue['login']>(async (req) => {
    const t = await auth.login(req)
    setState({ status: 'authenticated', session: toSession(t) })
  }, [])

  const register = useCallback<AuthContextValue['register']>(async (req) => {
    const t = await auth.register(req)
    setState({ status: 'authenticated', session: toSession(t) })
  }, [])

  const logout = useCallback(async () => {
    try {
      await auth.logout()
    } finally {
      setState({ status: 'anonymous' })
    }
  }, [])

  const value = useMemo(() => ({ ...state, login, register, logout }), [state, login, register, logout])
  return <AuthContext value={value}>{children}</AuthContext>
}
