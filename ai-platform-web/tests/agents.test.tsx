import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { AgentsPage } from '../src/features/agents/AgentsPage'
import { fakeFetch, json } from './fakeApi'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const model = {
  id: 'm1',
  provider_id: 'p1',
  name: 'llama3.2',
  enabled: true,
  capabilities: { context_window: 8192, max_output_tokens: 2048, supports_tools: true, supports_streaming: true },
  created_at: '',
}
const catalog = ['current_time', 'http_get', 'kb_search', 'memory_save', 'memory_search'].map((name) => ({
  name,
  version: '1',
  description: `faz ${name}`,
  risk: name === 'memory_save' ? 'draft' : 'read',
  idempotent: true,
  input_schema: {},
  available: true,
}))
const agent = {
  id: 'a1',
  workspace_id: 'w1',
  name: 'Atendente',
  instructions: 'Ajude.',
  model_id: 'm1',
  fallback_model_id: null,
  autonomy_level: 'assistant',
  status: 'draft',
  published_version: null,
  has_unpublished_changes: true,
  draft_revision: 1,
  objectives: [],
  generation: {},
  limits: {},
  created_at: '',
  updated_at: '',
}

const base = {
  'GET /api/v1/models': () => json(200, { items: [model] }),
  'GET /api/v1/workspaces': () => json(200, { items: [{ id: 'w1', name: 'Geral', is_default: true }] }),
  'GET /api/v1/tools': () => json(200, { items: catalog }),
  'GET /api/v1/agents': () => json(200, { items: [agent] }),
  'GET /api/v1/agents/a1': () => json(200, agent),
  'GET /api/v1/agents/a1/tools': () => json(200, { tools: [{ name: 'current_time' }, { name: 'memory_search' }], draft_revision: 1 }),
  'GET /api/v1/agents/a1/versions': () => json(200, { items: [] }),
  'GET /api/v1/agents/a1/files': () => json(200, { entries: [], truncated: false }),
}

type Fn = ReturnType<typeof fakeFetch>
const call = (fn: Fn, method: string, path: string) =>
  fn.mock.calls.find(([url, init]) => String(url) === path && (init?.method ?? 'GET') === method)
const bodyOf = (fn: Fn, method: string, path: string) => JSON.parse(String(call(fn, method, path)?.[1]?.body)) as Record<string, unknown>
const header = (fn: Fn, method: string, path: string, name: string) => new Headers(call(fn, method, path)?.[1]?.headers).get(name)
const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })

describe('AgentsPage', () => {
  it('cria um agente com o workspace padrão e sem regravar as ferramentas padrão', async () => {
    const fn = fakeFetch({ ...base, 'GET /api/v1/agents': () => json(200, { items: [] }), 'POST /api/v1/agents': () => json(201, agent) })
    render(<AgentsPage onGoToProviders={() => {}} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Novo agente' }))
    await screen.findByLabelText('Nome')
    type('Nome', 'Atendente')
    type('Instruções', 'Ajude.')
    type('Objetivos (um por linha)', 'Resolver dúvidas\n\nVender')
    fireEvent.click(screen.getByRole('button', { name: 'Salvar rascunho' }))

    expect(await screen.findByRole('heading', { name: 'Atendente' })).toBeDefined()
    expect(bodyOf(fn, 'POST', '/api/v1/agents')).toMatchObject({
      workspace_id: 'w1',
      name: 'Atendente',
      instructions: 'Ajude.',
      model_id: 'm1',
      fallback_model_id: null,
      objectives: ['Resolver dúvidas', 'Vender'],
      limits: { max_iterations: 10, max_tool_calls: 20, max_total_tokens: 200000, max_cost_usd: '0.50', timeout_seconds: 300 },
    })
    expect(call(fn, 'PUT', '/api/v1/agents/a1/tools')).toBeUndefined()
  })

  it('habilita http_get com domínios e grava as ferramentas com a revisão nova', async () => {
    const fn = fakeFetch({
      ...base,
      'PUT /api/v1/agents/a1': () => json(200, { ...agent, draft_revision: 2 }),
      'PUT /api/v1/agents/a1/tools': () => json(200, { tools: [], draft_revision: 3 }),
    })
    render(<AgentsPage onGoToProviders={() => {}} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Abrir Atendente' }))
    fireEvent.click(await screen.findByRole('checkbox', { name: /http_get/ }))
    const domains = screen.getByLabelText(/Domínios permitidos/)
    fireEvent.change(domains, { target: { value: 'api.exemplo.com\n*.exemplo.org' } })
    fireEvent.blur(domains)
    fireEvent.click(screen.getByRole('checkbox', { name: /memory_search/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Salvar rascunho' }))

    await vi.waitFor(() => expect(call(fn, 'PUT', '/api/v1/agents/a1/tools')).toBeDefined())
    expect(header(fn, 'PUT', '/api/v1/agents/a1', 'If-Match')).toBe('"1"')
    expect(header(fn, 'PUT', '/api/v1/agents/a1/tools', 'If-Match')).toBe('"2"')
    expect(bodyOf(fn, 'PUT', '/api/v1/agents/a1/tools')).toEqual({
      tools: [{ name: 'current_time' }, { name: 'http_get', config: { allowed_domains: ['api.exemplo.com', '*.exemplo.org'] } }],
    })
  })

  it('publica e mostra a versão publicada', async () => {
    let published = false
    const fn = fakeFetch({
      ...base,
      'GET /api/v1/agents/a1': () =>
        json(200, published ? { ...agent, published_version: 1, has_unpublished_changes: false } : agent),
      'POST /api/v1/agents/a1/publish': () => {
        published = true
        return json(201, { id: 'v1', agent_id: 'a1', version: 1, notes: 'primeira', snapshot: {}, published_at: '2026-12-11T12:00:00Z' })
      },
    })
    render(<AgentsPage onGoToProviders={() => {}} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Abrir Atendente' }))
    fireEvent.change(await screen.findByLabelText('Notas da versão'), { target: { value: 'primeira' } })
    fireEvent.click(screen.getByRole('button', { name: 'Publicar versão 1' }))

    expect(await screen.findByText(/versão publicada 1/)).toBeDefined()
    expect(await screen.findByText(/Versão 1 · .* · primeira/)).toBeDefined()
    expect(bodyOf(fn, 'POST', '/api/v1/agents/a1/publish')).toEqual({ notes: 'primeira' })
    expect(screen.getByRole('button', { name: 'Ativar' })).toBeDefined()
  })

  it('se as ferramentas forem recusadas depois de criar, salvar de novo atualiza o mesmo agente', async () => {
    let toolsCalls = 0
    const fn = fakeFetch({
      ...base,
      'GET /api/v1/agents': () => json(200, { items: [] }),
      'POST /api/v1/agents': () => json(201, agent),
      'PUT /api/v1/agents/a1': () => json(200, { ...agent, draft_revision: 3 }),
      'PUT /api/v1/agents/a1/tools': () =>
        ++toolsCalls === 1
          ? json(400, {
              code: 'validation_failed',
              detail: 'Verifique os campos informados.',
              errors: [{ field: 'tools[1].config.allowed_domains', message: 'endereços IP não são permitidos' }],
            })
          : json(200, { tools: [], draft_revision: 4 }),
    })
    render(<AgentsPage onGoToProviders={() => {}} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Novo agente' }))
    await screen.findByLabelText('Nome')
    type('Nome', 'Atendente')
    type('Instruções', 'Ajude.')
    fireEvent.click(screen.getByRole('checkbox', { name: /http_get/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Salvar rascunho' }))
    expect(await screen.findByText('endereços IP não são permitidos')).toBeDefined()
    // As ferramentas marcadas continuam na tela.
    expect((screen.getByRole('checkbox', { name: /http_get/ }) as HTMLInputElement).checked).toBe(true)

    fireEvent.click(screen.getByRole('button', { name: 'Salvar rascunho' }))
    await vi.waitFor(() => expect(toolsCalls).toBe(2))
    expect(fn.mock.calls.filter(([url, init]) => String(url) === '/api/v1/agents' && init?.method === 'POST')).toHaveLength(1)
    expect(header(fn, 'PUT', '/api/v1/agents/a1', 'If-Match')).toBe('"1"')
  })

  it('avisa quando o rascunho foi alterado em outra aba', async () => {
    fakeFetch({
      ...base,
      'PUT /api/v1/agents/a1': () => json(409, { code: 'stale_revision', detail: 'O agente foi alterado em outra aba ou sessão.' }),
    })
    render(<AgentsPage onGoToProviders={() => {}} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Abrir Atendente' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Salvar rascunho' }))
    expect((await screen.findByRole('alert')).textContent).toContain('alterado em outra aba')
    fireEvent.click(screen.getByRole('button', { name: 'Recarregar' }))
    // Depois de recarregar, nenhum aviso antigo fica na tela.
    await vi.waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  })

  it('duplicar abre a cópia com os dados dela, sem as versões do original', async () => {
    const copy = { ...agent, id: 'a2', name: 'Cópia de Atendente', instructions: 'Copiado.' }
    fakeFetch({
      ...base,
      'GET /api/v1/agents/a1': () => json(200, { ...agent, published_version: 1, has_unpublished_changes: false }),
      'GET /api/v1/agents/a1/versions': () =>
        json(200, { items: [{ id: 'v1', agent_id: 'a1', version: 1, snapshot: {}, published_at: '2026-12-11T12:00:00Z' }] }),
      'POST /api/v1/agents/a1/duplicate': () => json(201, copy),
      'GET /api/v1/agents/a2': () => json(200, copy),
      'GET /api/v1/agents/a2/tools': () => json(200, { tools: [{ name: 'current_time' }], draft_revision: 1 }),
      'GET /api/v1/agents/a2/versions': () => json(200, { items: [] }),
    })
    render(<AgentsPage onGoToProviders={() => {}} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Abrir Atendente' }))
    expect(await screen.findByText(/Versão 1 ·/)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Duplicar' }))

    expect(await screen.findByRole('heading', { name: 'Cópia de Atendente' })).toBeDefined()
    await vi.waitFor(() => expect((screen.getByLabelText('Instruções') as HTMLTextAreaElement).value).toBe('Copiado.'))
    expect(screen.queryByText(/Versão 1 ·/)).toBeNull()
    expect(screen.getByRole('status').textContent).toContain('Rascunho')
  })

  it('sem modelos, leva para Provedores', async () => {
    const go = vi.fn()
    fakeFetch({ ...base, 'GET /api/v1/models': () => json(200, { items: [] }) })
    render(<AgentsPage onGoToProviders={go} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Novo agente' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Ir para Provedores' }))
    expect(go).toHaveBeenCalledOnce()
  })
})

describe('AgentsPage: autonomia e arquivos', () => {
  it('oferece os quatro níveis de autonomia', async () => {
    fakeFetch(base)
    render(<AgentsPage onGoToProviders={() => {}} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Abrir Atendente' }))
    const select = (await screen.findByLabelText('Autonomia')) as HTMLSelectElement
    expect([...select.options].map((o) => o.value)).toEqual(['assistant', 'assisted', 'controlled_autonomous', 'proactive'])
  })

  it('lista, mostra e envia arquivos do agente', async () => {
    let entries = [{ path: 'notas.md', type: 'file', size: 3, modified: '' }]
    const fn = fakeFetch({
      ...base,
      'GET /api/v1/agents/a1/files': () => json(200, { entries, truncated: false }),
      'GET /api/v1/agents/a1/files/content': () => new Response('oi\n', { status: 200 }),
      'PUT /api/v1/agents/a1/files/content': () => {
        entries = [...entries, { path: 'dados.csv', type: 'file', size: 4, modified: '' }]
        return json(200, { existed: false, bytes: 4 })
      },
    })
    render(<AgentsPage onGoToProviders={() => {}} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Abrir Atendente' }))
    expect(await screen.findByText('notas.md')).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: 'Ver' }))
    expect((await screen.findByLabelText('Conteúdo de notas.md')).textContent).toContain('oi')

    const file = new File(['a,b\n'], 'dados.csv', { type: 'text/csv' })
    fireEvent.change(screen.getByLabelText('Arquivo para enviar'), { target: { files: [file] } })
    expect(await screen.findByText('dados.csv')).toBeDefined()
    const put = fn.mock.calls.find(([, init]) => init?.method === 'PUT')
    expect(String(put?.[0])).toBe('/api/v1/agents/a1/files/content?path=dados.csv')
    expect(new Headers(put?.[1]?.headers).get('Content-Type')).toBe('application/octet-stream')
  })
})
