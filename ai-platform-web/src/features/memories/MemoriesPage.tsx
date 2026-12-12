import { useEffect, useState, type FormEvent } from 'react'

import { listAgents, type Agent } from '../../services/agents'
import { createMemory, deleteMemory, listMemories, searchMemories, type Memory } from '../../services/memories'
import { ConfirmButton } from '../../shared/ConfirmButton'
import { noErrors, toFormErrors, type FormErrors } from '../../shared/errors'

type Sensitivity = NonNullable<Memory['sensitivity']>

const sensitivityLabel: Record<Sensitivity, string> = {
  public: 'Pública',
  internal: 'Interna',
  confidential: 'Confidencial',
}

const dateFmt = new Intl.DateTimeFormat('pt-BR', { dateStyle: 'short' })

/** De onde veio a memória, em linguagem simples. */
function sourceLabel(source: string) {
  if (source === 'user') return 'adicionada por você'
  if (source.startsWith('tool:')) return 'salva pelo agente'
  if (source.startsWith('conversation:')) return 'de uma conversa'
  return source
}

export function MemoriesPage() {
  const [agents, setAgents] = useState<Agent[]>([])
  const [items, setItems] = useState<Memory[] | null>(null)
  const [agentFilter, setAgentFilter] = useState('')
  const [query, setQuery] = useState('')
  const [searched, setSearched] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [adding, setAdding] = useState(false)

  const agentName = (id: string | null | undefined) =>
    id ? (agents.find((a) => a.id === id)?.name ?? 'agente removido') : 'todos os seus agentes'

  // Mudar o número recarrega a lista (ex.: ao limpar a busca).
  const [version, setVersion] = useState(0)
  const reload = () => setVersion((v) => v + 1)

  useEffect(() => {
    let active = true
    listMemories(agentFilter || undefined).then(
      (m) => {
        if (!active) return
        setItems(m)
        setSearched(null)
        setError(null)
      },
      (err: unknown) => active && setError(toFormErrors(err).message),
    )
    return () => {
      active = false
    }
  }, [agentFilter, version])

  useEffect(() => {
    let active = true
    listAgents().then(
      (a) => active && setAgents(a),
      () => {},
    )
    return () => {
      active = false
    }
  }, [])

  async function search(e: FormEvent) {
    e.preventDefault()
    const q = query.trim()
    if (!q) return reload()
    setError(null)
    try {
      setItems(await searchMemories(q))
      setSearched(q)
    } catch (err) {
      setError(toFormErrors(err).message)
    }
  }

  async function remove(id: string) {
    try {
      await deleteMemory(id)
      setItems((list) => list?.filter((m) => m.id !== id) ?? null)
    } catch (err) {
      setError(toFormErrors(err).message)
    }
  }

  return (
    <section className="stack">
      <header className="card-header">
        <h2>Memórias</h2>
        {!adding && (
          <button type="button" onClick={() => setAdding(true)}>
            Adicionar memória
          </button>
        )}
      </header>
      <p className="muted">
        Fatos que os seus agentes lembram entre conversas. Só você e os seus agentes veem estas memórias.
      </p>
      {adding && (
        <NewMemory
          agents={agents}
          onCancel={() => setAdding(false)}
          onCreated={(m) => {
            setAdding(false)
            setItems((list) => (list ? [m, ...list] : [m]))
          }}
        />
      )}
      <form onSubmit={(e) => void search(e)} className="searchbar">
        <label className="field">
          <span className="sr-only">Buscar</span>
          <input
            aria-label="Buscar memórias"
            placeholder="Buscar por significado (ex.: preferências de relatório)"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </label>
        <button type="submit" className="secondary">
          Buscar
        </button>
        <label className="field">
          <span className="sr-only">Agente</span>
          <select aria-label="Filtrar por agente" value={agentFilter} onChange={(e) => setAgentFilter(e.target.value)}>
            <option value="">Todas</option>
            {agents.map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}
              </option>
            ))}
          </select>
        </label>
      </form>
      {searched && (
        <p className="muted">
          Resultados para “{searched}”.{' '}
          <button
            type="button"
            className="link"
            onClick={() => {
              setQuery('')
              reload()
            }}
          >
            Limpar busca
          </button>
        </p>
      )}
      {error && (
        <p role="alert" className="form-error">
          {error}
        </p>
      )}
      {items === null ? (
        <p>Carregando…</p>
      ) : items.length === 0 ? (
        <p className="muted">{searched ? 'Nenhuma memória parecida.' : 'Nenhuma memória ainda.'}</p>
      ) : (
        <ul className="list" aria-label="Lista de memórias">
          {items.map((m) => (
            <li key={m.id} className="card">
              <span>
                {m.content}
                <span className="muted">
                  {' '}
                  · {agentName(m.agent_id)} · {sourceLabel(m.source)} · {sensitivityLabel[m.sensitivity]} ·{' '}
                  {dateFmt.format(new Date(m.created_at))}
                  {m.score != null ? ` · ${Math.round(m.score * 100)}% parecida` : ''}
                </span>
              </span>
              <ConfirmButton label="Excluir" onConfirm={() => remove(m.id)} />
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

function NewMemory({
  agents,
  onCreated,
  onCancel,
}: {
  agents: Agent[]
  onCreated: (m: Memory) => void
  onCancel: () => void
}) {
  const [content, setContent] = useState('')
  const [agentId, setAgentId] = useState('')
  const [sensitivity, setSensitivity] = useState<Sensitivity>('internal')
  const [errors, setErrors] = useState<FormErrors>(noErrors)
  const [busy, setBusy] = useState(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setErrors(noErrors)
    try {
      onCreated(await createMemory({ content, agent_id: agentId || null, sensitivity, expires_at: null }))
    } catch (err) {
      setErrors(toFormErrors(err))
      setBusy(false)
    }
  }

  return (
    <form className="card" onSubmit={(e) => void submit(e)}>
      <label className="field">
        O que os agentes devem lembrar
        <textarea rows={3} maxLength={8000} value={content} onChange={(e) => setContent(e.target.value)} />
        {errors.fields.content && <span className="field-error">{errors.fields.content}</span>}
      </label>
      <label className="field">
        Visível para
        <select value={agentId} onChange={(e) => setAgentId(e.target.value)}>
          <option value="">Todos os seus agentes</option>
          {agents.map((a) => (
            <option key={a.id} value={a.id}>
              Só {a.name}
            </option>
          ))}
        </select>
      </label>
      <label className="field">
        Sensibilidade
        <select value={sensitivity} onChange={(e) => setSensitivity(e.target.value as Sensitivity)}>
          {Object.entries(sensitivityLabel).map(([v, l]) => (
            <option key={v} value={v}>
              {l}
            </option>
          ))}
        </select>
      </label>
      {errors.message && (
        <p role="alert" className="form-error">
          {errors.message}
        </p>
      )}
      <div className="actions">
        <button type="submit" disabled={busy || !content.trim()}>
          Salvar
        </button>
        <button type="button" className="secondary" onClick={onCancel}>
          Cancelar
        </button>
      </div>
    </form>
  )
}
