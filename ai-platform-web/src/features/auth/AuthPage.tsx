import { useState, type FormEvent } from 'react'

import { ApiError } from '../../services/http'
import { useAuth } from './AuthContext'

type Mode = 'login' | 'register'

export function AuthPage() {
  const { login, register } = useAuth()
  const [mode, setMode] = useState<Mode>('login')
  const [error, setError] = useState<string | null>(null)
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(false)

  async function onSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    const value = (k: string) => String(form.get(k) ?? '')
    setBusy(true)
    setError(null)
    setFieldErrors({})
    try {
      if (mode === 'login') {
        await login({ email: value('email'), password: value('password') })
      } else {
        await register({
          name: value('name'),
          email: value('email'),
          password: value('password'),
          organization_name: value('organization_name'),
        })
      }
    } catch (err) {
      if (err instanceof ApiError) {
        setError(err.problem?.detail ?? 'Não foi possível concluir. Tente novamente.')
        setFieldErrors(Object.fromEntries((err.problem?.errors ?? []).map((f) => [f.field, f.message])))
      } else {
        setError('Sem conexão com o servidor.')
      }
    } finally {
      setBusy(false)
    }
  }

  const field = (name: string, label: string, type = 'text', autoComplete?: string) => (
    <label className="field">
      <span>{label}</span>
      <input name={name} type={type} autoComplete={autoComplete} required aria-invalid={!!fieldErrors[name]} />
      {fieldErrors[name] && <small className="field-error">{fieldErrors[name]}</small>}
    </label>
  )

  return (
    <section className="card">
      <h2>{mode === 'login' ? 'Entrar' : 'Criar conta'}</h2>
      <form onSubmit={onSubmit} noValidate>
        {mode === 'register' && field('name', 'Seu nome', 'text', 'name')}
        {field('email', 'E-mail', 'email', 'email')}
        {field('password', 'Senha', 'password', mode === 'login' ? 'current-password' : 'new-password')}
        {mode === 'register' && field('organization_name', 'Nome da organização', 'text', 'organization')}
        {error && (
          <p role="alert" className="form-error">
            {error}
          </p>
        )}
        <button type="submit" disabled={busy}>
          {mode === 'login' ? 'Entrar' : 'Criar conta'}
        </button>
      </form>
      <button
        type="button"
        className="link"
        onClick={() => {
          setMode(mode === 'login' ? 'register' : 'login')
          setError(null)
          setFieldErrors({})
        }}
      >
        {mode === 'login' ? 'Ainda não tem conta? Criar conta' : 'Já tem conta? Entrar'}
      </button>
    </section>
  )
}
