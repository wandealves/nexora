import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ProvidersPage } from '../src/features/providers/ProvidersPage'
import { fakeFetch, json } from './fakeApi'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const provider = {
  id: 'p1',
  name: 'Ollama local',
  type: 'ollama',
  base_url: 'http://ollama:11434',
  has_api_key: true,
  timeout_seconds: 60,
  last_test: null,
  created_at: '2026-12-11T00:00:00Z',
  updated_at: '2026-12-11T00:00:00Z',
}

const bodyOf = (fn: ReturnType<typeof fakeFetch>, method: string, path: string) => {
  const call = fn.mock.calls.find(([url, init]) => String(url) === path && init?.method === method)
  return call ? (JSON.parse(String(call[1]?.body)) as Record<string, unknown>) : undefined
}

const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })

describe('ProvidersPage', () => {
  it('cadastra um provedor sem enviar API key vazia', async () => {
    const fn = fakeFetch({
      'GET /api/v1/providers': () => json(200, { items: [], next_cursor: null }),
      'POST /api/v1/providers': () => json(201, { ...provider, has_api_key: false }),
      'GET /api/v1/models': () => json(200, { items: [] }),
    })
    render(<ProvidersPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Novo provedor' }))
    fireEvent.change(screen.getByLabelText('Tipo'), { target: { value: 'ollama' } })
    type('Nome', 'Ollama local')
    fireEvent.click(screen.getByRole('button', { name: 'Salvar provedor' }))

    expect(await screen.findByRole('article', { name: 'Ollama local' })).toBeDefined()
    expect(bodyOf(fn, 'POST', '/api/v1/providers')).toEqual({
      type: 'ollama',
      name: 'Ollama local',
      base_url: 'http://ollama:11434',
      timeout_seconds: 60,
    })
  })

  it('testa a conexão e adiciona um modelo da lista disponível', async () => {
    const fn = fakeFetch({
      'GET /api/v1/providers': () => json(200, { items: [provider] }),
      'GET /api/v1/models': () => json(200, { items: [] }),
      'POST /api/v1/providers/p1/test': () =>
        json(200, { ok: true, latency_ms: 12, available_models: ['llama3.2:1b'], tested_at: '2026-12-11T00:00:00Z' }),
      'POST /api/v1/models': (req) =>
        req.json().then((b: Record<string, unknown>) => json(201, { ...b, id: 'm1', enabled: true, created_at: '' })),
    })
    render(<ProvidersPage />)
    const card = await screen.findByRole('article', { name: 'Ollama local' })
    fireEvent.click(within(card).getByRole('button', { name: 'Testar' }))
    expect((await within(card).findByRole('status')).textContent).toContain('12 ms')

    fireEvent.click(within(card).getByRole('button', { name: 'Adicionar llama3.2:1b' }))
    fireEvent.change(within(card).getByLabelText('Janela de contexto'), { target: { value: '131072' } })
    fireEvent.click(within(card).getByRole('button', { name: 'Salvar modelo' }))

    expect(await within(card).findByText('llama3.2:1b', { selector: 'li span' })).toBeDefined()
    expect(within(card).queryByRole('button', { name: 'Adicionar llama3.2:1b' })).toBeNull()
    expect(bodyOf(fn, 'POST', '/api/v1/models')).toMatchObject({
      provider_id: 'p1',
      name: 'llama3.2:1b',
      capabilities: { context_window: 131072, max_output_tokens: 2048, supports_tools: false, supports_streaming: true },
      pricing: { input_per_million_usd: '0', output_per_million_usd: '0' },
    })
  })

  it('mostra o erro do teste sem a API key e não pré-preenche a chave ao editar', async () => {
    const fn = fakeFetch({
      'GET /api/v1/providers': () => json(200, { items: [provider] }),
      'GET /api/v1/models': () => json(200, { items: [] }),
      'POST /api/v1/providers/p1/test': () =>
        json(200, {
          ok: false,
          error_code: 'auth_failed',
          error_message: 'O provedor recusou a credencial.',
          tested_at: '2026-12-11T00:00:00Z',
        }),
      'PUT /api/v1/providers/p1': () => json(200, { ...provider, updated_at: '2026-12-11T00:01:00Z' }),
    })
    render(<ProvidersPage />)
    const card = await screen.findByRole('article', { name: 'Ollama local' })
    fireEvent.click(within(card).getByRole('button', { name: 'Testar' }))
    expect((await within(card).findByRole('status')).textContent).toBe('O provedor recusou a credencial.')

    fireEvent.click(within(card).getByRole('button', { name: 'Editar' }))
    const key = screen.getByLabelText('API key') as HTMLInputElement
    expect(key.value).toBe('')
    expect(key.placeholder).toBe('Deixe vazio para manter a atual')
    fireEvent.click(screen.getByRole('button', { name: 'Salvar provedor' }))

    await screen.findByRole('button', { name: 'Novo provedor' })
    expect(bodyOf(fn, 'PUT', '/api/v1/providers/p1')).not.toHaveProperty('api_key')
  })

  it('mostra os erros por campo da validação', async () => {
    fakeFetch({
      'GET /api/v1/providers': () => json(200, { items: [] }),
      'POST /api/v1/providers': () =>
        json(400, {
          code: 'validation_failed',
          detail: 'Verifique os campos informados.',
          errors: [{ field: 'base_url', message: 'use https (http só é aceito para hosts liberados pelo administrador)' }],
        }),
    })
    render(<ProvidersPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Novo provedor' }))
    type('Nome', 'X')
    type('URL base', 'http://api.exemplo.com')
    fireEvent.click(screen.getByRole('button', { name: 'Salvar provedor' }))
    expect(await screen.findByText(/use https/)).toBeDefined()
  })
})
