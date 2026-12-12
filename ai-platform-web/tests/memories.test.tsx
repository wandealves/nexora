import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { MemoriesPage } from '../src/features/memories/MemoriesPage'
import { fakeFetch, json } from './fakeApi'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const memory = (id: string, content: string, extra: Record<string, unknown> = {}) => ({
  id,
  agent_id: null,
  type: 'semantic',
  content,
  source: 'user',
  confidence: 1,
  sensitivity: 'internal',
  expires_at: null,
  created_at: '2026-12-11T10:00:00Z',
  ...extra,
})

describe('MemoriesPage', () => {
  it('lista, busca por significado e exclui com confirmação', async () => {
    const fn = fakeFetch({
      'GET /api/v1/agents': () => json(200, { items: [{ id: 'a1', name: 'Atendente' }] }),
      'GET /api/v1/memories': (req) =>
        new URL(req.url).searchParams.get('q')
          ? json(200, { items: [memory('m1', 'Prefiro PDF', { score: 0.87 })] })
          : json(200, {
              items: [
                memory('m1', 'Prefiro PDF'),
                memory('m2', 'Cliente Acme', { agent_id: 'a1', source: 'tool:memory_save' }),
              ],
            }),
      'DELETE /api/v1/memories/m2': () => new Response(null, { status: 204 }),
    })
    render(<MemoriesPage />)
    expect(await screen.findByText('Prefiro PDF')).toBeDefined()
    await waitFor(() => expect(screen.getByText(/Atendente · salva pelo agente/)).toBeDefined())

    fireEvent.change(screen.getByLabelText('Buscar memórias'), { target: { value: 'formato de relatório' } })
    fireEvent.click(screen.getByRole('button', { name: 'Buscar' }))
    expect(await screen.findByText(/87% parecida/)).toBeDefined()
    expect(screen.queryByText('Cliente Acme')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Limpar busca' }))
    expect(await screen.findByText('Cliente Acme')).toBeDefined()

    const [, second] = screen.getAllByRole('button', { name: 'Excluir' })
    if (!second) throw new Error('sem o botão da segunda memória')
    fireEvent.click(second)
    expect(fn.mock.calls.some(([, init]) => init?.method === 'DELETE')).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: 'Confirmar exclusão' }))
    await waitFor(() => expect(screen.queryByText('Cliente Acme')).toBeNull())
  })

  it('adiciona memória e mostra quando os embeddings estão fora do ar', async () => {
    let down = true
    fakeFetch({
      'GET /api/v1/agents': () => json(200, { items: [] }),
      'GET /api/v1/memories': () => json(200, { items: [] }),
      'POST /api/v1/memories': async (req) => {
        if (down) {
          return json(503, {
            type: 'about:blank',
            title: 'Service Unavailable',
            status: 503,
            code: 'embeddings_unavailable',
            detail: 'O serviço de embeddings está indisponível.',
          })
        }
        const body = (await req.json()) as { content: string; agent_id: string | null }
        expect(body.agent_id).toBeNull()
        return json(201, memory('m9', body.content))
      },
    })
    render(<MemoriesPage />)
    expect(await screen.findByText('Nenhuma memória ainda.')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Adicionar memória' }))
    fireEvent.change(screen.getByLabelText('O que os agentes devem lembrar'), { target: { value: 'Moro em Lisboa' } })
    fireEvent.click(screen.getByRole('button', { name: 'Salvar' }))
    expect(await screen.findByText(/embeddings está indisponível/)).toBeDefined()
    down = false
    fireEvent.click(screen.getByRole('button', { name: 'Salvar' }))
    expect(await screen.findByText('Moro em Lisboa')).toBeDefined()
  })
})
