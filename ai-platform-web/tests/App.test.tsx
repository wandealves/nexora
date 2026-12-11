import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { App } from '../src/app/App'
import { setAccessToken } from '../src/services/http'
import { fakeFetch, json, session } from './fakeApi'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  setAccessToken(null)
})

const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })

describe('App', () => {
  it('restaura a sessão pelo cookie ao abrir', async () => {
    fakeFetch({ 'POST /api/v1/auth/refresh': () => json(200, { ...session, access_token: 't' }) })
    render(<App />)
    expect(await screen.findByText('Empresa da Ana')).toBeDefined()
  })

  it('mostra o login quando não há sessão e entra com e-mail e senha', async () => {
    const fn = fakeFetch({
      'POST /api/v1/auth/refresh': () => json(401, { code: 'invalid_refresh_token' }),
      'POST /api/v1/auth/login': () => json(200, { ...session, access_token: 't' }),
    })
    render(<App />)

    await screen.findByLabelText('E-mail')
    type('E-mail', 'ana@exemplo.com')
    type('Senha', 'uma-senha-bem-longa')
    fireEvent.click(screen.getByRole('button', { name: 'Entrar' }))

    expect(await screen.findByText('Ana')).toBeDefined()
    const loginCall = fn.mock.calls.find(([url]) => String(url) === '/api/v1/auth/login')
    expect(JSON.parse(String(loginCall?.[1]?.body))).toEqual({ email: 'ana@exemplo.com', password: 'uma-senha-bem-longa' })
  })

  it('mostra os erros por campo devolvidos pelo cadastro', async () => {
    fakeFetch({
      'POST /api/v1/auth/refresh': () => json(401, {}),
      'POST /api/v1/auth/register': () =>
        json(400, {
          type: 'about:blank',
          title: 'Bad Request',
          status: 400,
          code: 'validation_failed',
          detail: 'Verifique os campos informados.',
          errors: [{ field: 'password', message: 'deve ter entre 12 e 128 caracteres' }],
        }),
    })
    render(<App />)
    fireEvent.click(await screen.findByRole('button', { name: /Criar conta/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Criar conta' }))

    expect(await screen.findByText('deve ter entre 12 e 128 caracteres')).toBeDefined()
    expect(screen.getByRole('alert').textContent).toBe('Verifique os campos informados.')
  })

  it('sai e volta para o login', async () => {
    fakeFetch({
      'POST /api/v1/auth/refresh': () => json(200, { ...session, access_token: 't' }),
      'POST /api/v1/auth/logout': () => new Response(null, { status: 204 }),
    })
    render(<App />)
    fireEvent.click(await screen.findByRole('button', { name: 'Sair' }))
    expect(await screen.findByRole('button', { name: 'Entrar' })).toBeDefined()
  })
})
