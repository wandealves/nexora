import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { App } from '../src/app/App'
import { ApprovalsPage } from '../src/features/approvals/ApprovalsPage'
import { APPROVALS_CHANGED } from '../src/services/approvals'
import { setAccessToken } from '../src/services/http'
import { fakeFetch, json, session } from './fakeApi'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  setAccessToken(null)
})

const pending = {
  id: 'ap1',
  run_id: 'r1',
  agent_id: 'a1',
  agent_name: 'Atendente',
  conversation_id: 'c1',
  task_id: null,
  tool_name: 'fs_write',
  tool_version: '1',
  risk: 'write',
  arguments: { path: 'notas.md', content: 'linha 1\nlinha 2' },
  status: 'pending',
  expires_at: '2026-12-13T10:00:00Z',
  created_at: '2026-12-12T10:00:00Z',
}

type Fn = ReturnType<typeof fakeFetch>
const posts = (fn: Fn, path: string) =>
  fn.mock.calls.filter(([url, init]) => String(url) === path && init?.method === 'POST')

describe('Approval Center', () => {
  it('mostra o número de pedidos pendentes na navegação', async () => {
    fakeFetch({
      'POST /api/v1/auth/refresh': () => json(200, { ...session, access_token: 't' }),
      'GET /api/v1/approvals': () => json(200, { items: [pending], pending_count: 1 }),
    })
    render(<App />)
    expect(await screen.findByLabelText('1 pendente(s)')).toBeDefined()
  })

  it('decidir em qualquer lugar atualiza o contador na hora', async () => {
    let count = 1
    fakeFetch({
      'POST /api/v1/auth/refresh': () => json(200, { ...session, access_token: 't' }),
      'GET /api/v1/approvals': () => json(200, { items: count ? [pending] : [], pending_count: count }),
    })
    render(<App />)
    expect(await screen.findByLabelText('1 pendente(s)')).toBeDefined()
    count = 0
    window.dispatchEvent(new Event(APPROVALS_CHANGED))
    await waitFor(() => expect(screen.queryByLabelText('1 pendente(s)')).toBeNull())
  })

  it('mostra o pedido com os argumentos exatos e aprova', async () => {
    let items = [pending]
    const fn = fakeFetch({
      'GET /api/v1/approvals': () => json(200, { items, pending_count: items.length }),
      'POST /api/v1/approvals/ap1/approve': () => {
        items = []
        return json(200, { ...pending, status: 'approved' })
      },
    })
    const changed = vi.fn()
    render(<ApprovalsPage onChanged={changed} />)
    const card = await screen.findByRole('article', { name: 'Pedido de aprovação: fs_write' })
    expect(card.textContent).toContain('Criar ou substituir um arquivo')
    expect(card.textContent).toContain('notas.md')
    // O conteúdo aparece inteiro, com as quebras de linha.
    expect(card.querySelector('pre')?.textContent).toBe('linha 1\nlinha 2')

    fireEvent.click(screen.getByRole('button', { name: 'Aprovar' }))
    expect(await screen.findByText(/Aprovado: o agente vai continuar/)).toBeDefined()
    expect(posts(fn, '/api/v1/approvals/ap1/approve')).toHaveLength(1)
    expect(await screen.findByText('Nenhum pedido esperando por você.')).toBeDefined()
    expect(changed).toHaveBeenCalled()
  })

  it('recusa com motivo', async () => {
    const fn = fakeFetch({
      'GET /api/v1/approvals': () => json(200, { items: [pending], pending_count: 1 }),
      'POST /api/v1/approvals/ap1/reject': () => json(200, { ...pending, status: 'rejected', reason: 'não' }),
    })
    render(<ApprovalsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Recusar' }))
    fireEvent.change(screen.getByLabelText(/Motivo/), { target: { value: '  use outra pasta ' } })
    fireEvent.click(screen.getByRole('button', { name: 'Confirmar recusa' }))
    await waitFor(() => expect(posts(fn, '/api/v1/approvals/ap1/reject')).toHaveLength(1))
    expect(JSON.parse(String(posts(fn, '/api/v1/approvals/ap1/reject')[0]?.[1]?.body))).toEqual({
      reason: 'use outra pasta',
    })
  })

  it('explica quando o pedido já foi decidido', async () => {
    fakeFetch({
      'GET /api/v1/approvals': () => json(200, { items: [pending], pending_count: 1 }),
      'POST /api/v1/approvals/ap1/approve': () =>
        json(409, { code: 'approval_expired', detail: 'O prazo deste pedido terminou.' }),
    })
    render(<ApprovalsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Aprovar' }))
    expect((await screen.findByRole('alert')).textContent).toContain('O prazo deste pedido terminou.')
  })
})
