import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { TasksPage } from '../src/features/tasks/TasksPage'
import { fakeFetch, json } from './fakeApi'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const agent = { id: 'a1', name: 'Pesquisador', status: 'active', published_version: 1 }
const run = (status: string, extra: Record<string, unknown> = {}) => ({
  id: 'r1',
  task_id: 't1',
  conversation_id: null,
  agent_version_id: 'v1',
  status,
  created_at: '2026-12-11T10:00:00Z',
  ...extra,
})
const task = (status: string, extra: Record<string, unknown> = {}) => ({
  id: 't1',
  agent_id: 'a1',
  agent_name: 'Pesquisador',
  workspace_id: 'w1',
  title: 'Relatório',
  input: 'Resuma as notícias',
  result: null,
  status,
  latest_run: run(status),
  created_at: '2026-12-11T10:00:00Z',
  ...extra,
})

describe('TasksPage', () => {
  it('cria a tarefa e acompanha até o resultado', async () => {
    const states = [task('queued'), task('running'), task('succeeded', { result: 'Três notícias.' })]
    let gets = 0
    const fn = fakeFetch({
      'GET /api/v1/tasks': () => json(200, { items: [] }),
      'GET /api/v1/agents': () => json(200, { items: [agent] }),
      'POST /api/v1/tasks': () => json(202, task('queued')),
      'GET /api/v1/tasks/t1': () => json(200, states[Math.min(gets++, states.length - 1)]),
      'GET /api/v1/tasks/t1/executions': () =>
        json(200, { items: [run('succeeded', { usage: { input_tokens: 10, output_tokens: 5, cost_usd: '0.01' } })] }),
    })
    render(<TasksPage onGoToAgents={() => {}} pollMs={5} />)
    expect(await screen.findByText(/Nenhuma tarefa ainda/)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Nova tarefa' }))
    fireEvent.change(await screen.findByLabelText('O que o agente deve fazer'), { target: { value: 'Resuma as notícias' } })
    fireEvent.click(screen.getByRole('button', { name: 'Enviar tarefa' }))

    expect((await screen.findByTestId('task-result')).textContent).toBe('Três notícias.')
    expect(screen.getByTestId('task-status').textContent).toBe('Concluída')
    expect(screen.queryByRole('button', { name: 'Cancelar' })).toBeNull()
    expect(await screen.findByText('0.01')).toBeDefined()

    const post = fn.mock.calls.find(([, init]) => init?.method === 'POST')
    expect(JSON.parse(String(post?.[1]?.body))).toEqual({ agent_id: 'a1', input: 'Resuma as notícias' })
    expect(new Headers(post?.[1]?.headers).get('Idempotency-Key')).toMatch(/^[0-9a-f-]{36}$/)
    // Parou de consultar depois de concluir.
    const n = gets
    await new Promise((r) => setTimeout(r, 30))
    expect(gets).toBe(n)
  })

  it('cancela uma tarefa em execução', async () => {
    let cancelled = false
    const fn = fakeFetch({
      'GET /api/v1/tasks': () => json(200, { items: [task('running')] }),
      'GET /api/v1/tasks/t1': () => json(200, cancelled ? task('cancelled') : task('running')),
      'POST /api/v1/tasks/t1/cancel': () => {
        cancelled = true
        return json(202, task('cancelled'))
      },
      'GET /api/v1/tasks/t1/executions': () => json(200, { items: [run('cancelled')] }),
    })
    render(<TasksPage onGoToAgents={() => {}} pollMs={5} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Abrir' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Cancelar' }))
    await waitFor(() => expect(screen.getByTestId('task-status').textContent).toBe('Cancelada'))
    expect(fn.mock.calls.filter(([, init]) => init?.method === 'POST')).toHaveLength(1)
  })

  it('mostra o motivo da falha', async () => {
    fakeFetch({
      'GET /api/v1/tasks': () => json(200, { items: [task('failed')] }),
      'GET /api/v1/tasks/t1': () =>
        json(200, task('failed', { latest_run: run('failed', { error_code: 'tool_error_limit' }) })),
      'GET /api/v1/tasks/t1/executions': () => json(200, { items: [] }),
    })
    render(<TasksPage onGoToAgents={() => {}} pollMs={5} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Abrir' }))
    expect(await screen.findByText(/ferramentas do agente falharam/)).toBeDefined()
  })
})
