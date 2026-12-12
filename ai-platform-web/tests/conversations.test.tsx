import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ChatView } from '../src/features/conversations/ChatView'
import { subscribe, type ConversationEvent } from '../src/services/conversations'
import { fakeFetch, json } from './fakeApi'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

/** Stream SSE controlado pelo teste. */
function sseStream() {
  const enc = new TextEncoder()
  let ctrl!: ReadableStreamDefaultController<Uint8Array>
  const body = new ReadableStream<Uint8Array>({ start: (c) => void (ctrl = c) })
  let n = 0
  return {
    response: () => new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } }),
    raw: (text: string) => ctrl.enqueue(enc.encode(text)),
    emit(type: string, data: Record<string, unknown>, run = 'r1') {
      n++
      const env = { type, run_id: run, seq: n, occurred_at: '', data }
      ctrl.enqueue(enc.encode(`id: 1-${n}\nevent: ${type}\ndata: ${JSON.stringify(env)}\n\n`))
    },
    close: () => ctrl.close(),
  }
}

const conv = {
  id: 'c1',
  workspace_id: 'w1',
  agent_id: 'a1',
  agent_name: 'Atendente',
  title: 'Dúvida',
  status: 'active',
  active_run_id: null,
  last_message_at: null,
  created_at: '',
  updated_at: '',
}
const msg = (id: string, role: string, content: string) => ({
  id,
  conversation_id: 'c1',
  role,
  content,
  run_id: 'r1',
  tool_call_id: null,
  created_at: '',
})
const run = (status: string, extra: Record<string, unknown> = {}) => ({
  id: 'r1',
  agent_version_id: 'v1',
  conversation_id: 'c1',
  status,
  created_at: '',
  ...extra,
})

type Fn = ReturnType<typeof fakeFetch>
const calls = (fn: Fn, method: string, path: string) =>
  fn.mock.calls.filter(([url, init]) => String(url).split('?')[0] === path && (init?.method ?? 'GET') === method)
const header = (fn: Fn, method: string, path: string, name: string, i = 0) =>
  new Headers(calls(fn, method, path)[i]?.[1]?.headers).get(name)

function setup(overrides: Record<string, (req: Request) => Response | Promise<Response>> = {}) {
  const stream = sseStream()
  let history = [msg('m0', 'user', 'Oi antes'), msg('m0b', 'assistant', 'Olá antes')]
  const fn = fakeFetch({
    'GET /api/v1/conversations/c1': () => json(200, conv),
    'GET /api/v1/conversations/c1/messages': () => json(200, { items: [...history].reverse() }),
    'GET /api/v1/conversations/c1/events': () => stream.response(),
    'POST /api/v1/conversations/c1/messages': () =>
      json(202, { message: msg('m1', 'user', 'Qual o horário?'), run: run('queued') }),
    'GET /api/v1/runs/r1': () => json(200, run('running')),
    ...overrides,
  })
  render(<ChatView conversationId="c1" onBack={() => {}} />)
  return { fn, stream, setHistory: (h: typeof history) => (history = h) }
}

async function typeAndSend(text: string) {
  const box = await screen.findByLabelText('Mensagem')
  fireEvent.change(box, { target: { value: text } })
  fireEvent.keyDown(box, { key: 'Enter' })
}

describe('ChatView', () => {
  it('envia com Idempotency-Key e mostra a resposta chegando aos poucos', async () => {
    const { fn, stream, setHistory } = setup()
    expect(await screen.findByText('Olá antes')).toBeDefined()
    await typeAndSend('Qual o horário?')
    await waitFor(() => expect(calls(fn, 'POST', '/api/v1/conversations/c1/messages')).toHaveLength(1))
    expect(header(fn, 'POST', '/api/v1/conversations/c1/messages', 'Idempotency-Key')).toMatch(/^[0-9a-f-]{36}$/)
    expect(await screen.findByText('Qual o horário?')).toBeDefined()
    expect(screen.getByRole('button', { name: 'Parar' })).toBeDefined()

    act(() => stream.emit('run.status_changed', { status: 'running' }))
    act(() => stream.emit('message.delta', { text: 'Das 9h' }))
    await waitFor(() => expect(screen.getByTestId('partial').textContent).toContain('Das 9h'))
    expect(screen.getByTestId('partial').textContent).not.toContain('às 18h')
    act(() => stream.emit('message.delta', { text: ' às 18h.' }))
    await waitFor(() => expect(screen.getByTestId('partial').textContent).toContain('Das 9h às 18h.'))

    const final = msg('m2', 'assistant', 'Das 9h às 18h.')
    setHistory([msg('m0', 'user', 'Oi antes'), msg('m0b', 'assistant', 'Olá antes'), msg('m1', 'user', 'Qual o horário?'), final])
    act(() => stream.emit('message.completed', { message: final }))
    act(() => stream.emit('run.status_changed', { status: 'succeeded' }))
    await waitFor(() => expect(screen.queryByTestId('partial')).toBeNull())
    expect(screen.getAllByText('Das 9h às 18h.')).toHaveLength(1)
    expect(await screen.findByRole('button', { name: 'Enviar' })).toBeDefined()
  })

  it('mostra as ferramentas usadas na resposta em andamento', async () => {
    const { stream, setHistory } = setup()
    await typeAndSend('Que horas são?')
    expect(await screen.findByRole('button', { name: 'Parar' })).toBeDefined()
    act(() => stream.emit('run.status_changed', { status: 'running' }))
    act(() => stream.emit('tool.called', { tool_call_id: 't1', name: 'current_time', arguments: {} }))
    await waitFor(() => expect(screen.getByTestId('tool-line').textContent).toBe('Consultando a hora…'))
    act(() =>
      stream.emit('tool.completed', { tool_call_id: 't1', name: 'current_time', ok: true, summary: '2026-12-11T10:00Z' }),
    )
    await waitFor(() => expect(screen.getByTestId('tool-line').textContent).toContain('Consultando a hora ✓'))
    expect(screen.getByTestId('tool-line').textContent).toContain('2026-12-11T10:00Z')
    act(() => stream.emit('tool.called', { tool_call_id: 't2', name: 'http_get', arguments: { url: 'https://x' } }))
    act(() => stream.emit('tool.completed', { tool_call_id: 't2', name: 'http_get', ok: false, summary: '' }))
    await waitFor(() => expect(screen.getAllByTestId('tool-line').at(1)?.textContent).toContain('falhou'))

    const final = msg('m2', 'assistant', 'São 10h.')
    setHistory([msg('m1', 'user', 'Que horas são?'), final])
    act(() => stream.emit('message.completed', { message: final }))
    act(() => stream.emit('run.status_changed', { status: 'succeeded' }))
    await waitFor(() => expect(screen.queryAllByTestId('tool-line')).toHaveLength(0))
    expect(await screen.findByText('São 10h.')).toBeDefined()
  })

  it('explica quando o limite mensal da organização acaba', async () => {
    const { stream } = setup({
      'GET /api/v1/runs/r1': () => json(200, run('failed', { error_code: 'org_budget_exceeded' })),
    })
    await typeAndSend('Oi')
    expect(await screen.findByRole('button', { name: 'Parar' })).toBeDefined()
    act(() => stream.emit('run.status_changed', { status: 'failed', error_code: 'org_budget_exceeded' }))
    expect(await screen.findByText(/limite de gasto mensal da organização/)).toBeDefined()
  })

  it('Shift+Enter não envia', async () => {
    const { fn } = setup()
    const box = await screen.findByLabelText('Mensagem')
    fireEvent.change(box, { target: { value: 'linha 1' } })
    fireEvent.keyDown(box, { key: 'Enter', shiftKey: true })
    expect(calls(fn, 'POST', '/api/v1/conversations/c1/messages')).toHaveLength(0)
  })

  it('Parar interrompe e avisa', async () => {
    const { fn } = setup({
      'POST /api/v1/conversations/c1/stop': () =>
        json(202, run('cancelled', { error_code: 'cancelled', error_message: 'Execução interrompida pelo usuário.' })),
    })
    await typeAndSend('Qual o horário?')
    fireEvent.click(await screen.findByRole('button', { name: 'Parar' }))
    expect(await screen.findByText('Resposta interrompida.')).toBeDefined()
    expect(calls(fn, 'POST', '/api/v1/conversations/c1/stop')).toHaveLength(1)
    expect(await screen.findByRole('button', { name: 'Enviar' })).toBeDefined()
  })

  it('mostra quando já há uma resposta em andamento', async () => {
    setup({
      'POST /api/v1/conversations/c1/messages': () =>
        json(409, { code: 'run_in_progress', status: 409, title: 'Conflict', type: 'about:blank', detail: 'O agente ainda está respondendo.' }),
    })
    await typeAndSend('Outra')
    expect(await screen.findByText('O agente ainda está respondendo.')).toBeDefined()
  })

  it('explica o erro do Run em linguagem simples', async () => {
    const { stream } = setup({
      'GET /api/v1/runs/r1': () => json(200, run('failed', { error_code: 'provider_auth_failed' })),
    })
    await typeAndSend('Qual o horário?')
    await screen.findByRole('button', { name: 'Parar' })
    act(() => stream.emit('run.error', { code: 'provider_auth_failed', message: 'chave recusada', retryable: false }))
    act(() => stream.emit('run.status_changed', { status: 'failed', error_code: 'provider_auth_failed' }))
    expect(await screen.findByRole('alert')).toHaveProperty('textContent', expect.stringContaining('O provedor recusou a chave de API'))
  })

  it('reenvio após falha de rede reaproveita a Idempotency-Key', async () => {
    let attempt = 0
    const { fn } = setup({
      'POST /api/v1/conversations/c1/messages': () => {
        attempt++
        if (attempt === 1) throw new TypeError('Failed to fetch')
        return json(202, { message: msg('m1', 'user', 'Qual o horário?'), run: run('queued') })
      },
    })
    await typeAndSend('Qual o horário?')
    expect(await screen.findByText(/Sem conexão/)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Enviar' }))
    await waitFor(() => expect(calls(fn, 'POST', '/api/v1/conversations/c1/messages')).toHaveLength(2))
    const k = (i: number) => header(fn, 'POST', '/api/v1/conversations/c1/messages', 'Idempotency-Key', i)
    expect(k(0)).toBe(k(1))
  })

  it('ao abrir com resposta em andamento, mostra que o texto começou no meio', async () => {
    const { stream } = setup({
      'GET /api/v1/conversations/c1': () => json(200, { ...conv, active_run_id: 'r1' }),
    })
    await screen.findByRole('button', { name: 'Parar' })
    act(() => stream.emit('message.delta', { text: 'final da frase' }))
    await waitFor(() => expect(screen.getByTestId('partial').textContent).toContain('… final da frase'))
  })
})

describe('subscribe', () => {
  it('lê eventos quebrados entre pedaços, ignora ping e reconecta com Last-Event-ID', async () => {
    const first = sseStream()
    const second = sseStream()
    const fn = fakeFetch({})
    fn.mockImplementationOnce(async () => first.response()).mockImplementationOnce(async () => second.response())
    const got: ConversationEvent[] = []
    let opens = 0
    const ctrl = new AbortController()
    const done = subscribe('c1', { onEvent: (e) => got.push(e), onOpen: () => void opens++ }, ctrl.signal, 1)

    const env = JSON.stringify({ type: 'message.delta', run_id: 'r1', seq: 1, occurred_at: '', data: { text: 'a' } })
    first.raw(': ping\n\n')
    first.raw(`id: 5-0\nevent: message.delta\nda`)
    first.raw(`ta: ${env}\n\n`)
    await waitFor(() => expect(got).toHaveLength(1))
    first.close()

    await waitFor(() => expect(fn).toHaveBeenCalledTimes(2))
    expect(new Headers(fn.mock.calls[1]?.[1]?.headers).get('Last-Event-ID')).toBe('5-0')
    second.emit('message.delta', { text: 'b' })
    await waitFor(() => expect(got.map((e) => (e.data as { text: string }).text)).toEqual(['a', 'b']))
    expect(opens).toBe(2)
    ctrl.abort()
    await done
  })

  it('para sem reconectar quando a conversa não existe', async () => {
    const fn = fakeFetch({
      'GET /api/v1/conversations/c1/events': () => json(404, { code: 'conversation_not_found', status: 404, title: 'Not Found', type: 'about:blank' }),
    })
    const onFatal = vi.fn()
    await subscribe('c1', { onEvent: () => {}, onFatal }, new AbortController().signal, 1)
    expect(onFatal).toHaveBeenCalledOnce()
    expect(fn).toHaveBeenCalledOnce()
  })
})

describe('ChatView com aprovação', () => {
  const args = { path: 'notas.md', content: 'oi' }

  it('mostra o pedido na conversa, aprova e continua no mesmo stream', async () => {
    const { fn, stream, setHistory } = setup({
      'POST /api/v1/approvals/ap1/approve': () => json(200, {}),
    })
    await typeAndSend('Crie notas.md')
    expect(await screen.findByRole('button', { name: 'Parar' })).toBeDefined()
    act(() => stream.emit('run.status_changed', { status: 'running' }))
    act(() => stream.emit('message.delta', { text: 'Vou criar.' }))
    act(() =>
      stream.emit('approval.requested', { approval_id: 'ap1', tool_call_id: 't1', name: 'fs_write', risk: 'write', arguments: args }),
    )
    act(() => stream.emit('run.status_changed', { status: 'waiting_for_approval' }))
    const card = await screen.findByRole('article', { name: 'Pedido de aprovação: fs_write' })
    expect(card.textContent).toContain('notas.md')

    fireEvent.click(screen.getByRole('button', { name: 'Aprovar' }))
    await waitFor(() => expect(calls(fn, 'POST', '/api/v1/approvals/ap1/approve')).toHaveLength(1))
    await waitFor(() => expect(screen.queryByRole('article')).toBeNull())

    // O Run volta à fila e retoma; o texto já mostrado continua.
    act(() => stream.emit('approval.decided', { approval_id: 'ap1', decision: 'approved' }))
    act(() => stream.emit('run.status_changed', { status: 'queued' }))
    act(() => stream.emit('run.status_changed', { status: 'running' }))
    act(() => stream.emit('message.delta', { text: ' Pronto.' }))
    await waitFor(() => expect(screen.getByTestId('partial').textContent).toContain('Vou criar. Pronto.'))

    const final = msg('m2', 'assistant', 'Vou criar. Pronto.')
    setHistory([msg('m1', 'user', 'Crie notas.md'), final])
    act(() => stream.emit('message.completed', { message: final }))
    act(() => stream.emit('run.status_changed', { status: 'succeeded' }))
    expect(await screen.findByText('Vou criar. Pronto.')).toBeDefined()
  })

  it('ao abrir com o Run esperando, busca e mostra o pedido pendente', async () => {
    setup({
      'GET /api/v1/conversations/c1': () => json(200, { ...conv, active_run_id: 'r1' }),
      'GET /api/v1/runs/r1': () => json(200, run('waiting_for_approval')),
      'GET /api/v1/approvals': () =>
        json(200, {
          items: [{ id: 'ap9', run_id: 'r1', tool_name: 'shell_exec', risk: 'write', arguments: { command: 'wc -l notas.md' } }],
          pending_count: 1,
        }),
    })
    const card = await screen.findByRole('article', { name: 'Pedido de aprovação: shell_exec' })
    expect(card.querySelector('pre')?.textContent).toBe('wc -l notas.md')
    expect(screen.getByTestId('partial').textContent).toContain('Aguardando a sua aprovação')
  })

  it('explica quando o pedido venceu', async () => {
    const { stream } = setup({ 'GET /api/v1/runs/r1': () => json(200, run('failed', { error_code: 'approval_expired' })) })
    await typeAndSend('Crie notas.md')
    act(() => stream.emit('run.status_changed', { status: 'failed', error_code: 'approval_expired' }))
    expect((await screen.findByRole('alert')).textContent).toContain('venceu sem resposta')
  })
})
