import { createContext, useContext } from 'react'

import type { LoginRequest, RegisterRequest } from '../../services/auth'
import type { AccessToken } from '../../services/http'

export type Session = Pick<AccessToken, 'user' | 'organization' | 'role'>

export type AuthState =
  | { status: 'loading' }
  | { status: 'anonymous' }
  | { status: 'authenticated'; session: Session }

export type AuthContextValue = AuthState & {
  login: (req: LoginRequest) => Promise<void>
  register: (req: RegisterRequest) => Promise<void>
  logout: () => Promise<void>
}

export const AuthContext = createContext<AuthContextValue | null>(null)

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext)
  if (!ctx) throw new Error('useAuth precisa estar dentro de <AuthProvider>')
  return ctx
}
