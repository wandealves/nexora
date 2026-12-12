import { useEffect, useState } from 'react'

import { listAgents, type Agent, type AgentStatus } from '../../services/agents'
import { toFormErrors } from '../../shared/errors'
import { AgentEditor, statusLabel } from './AgentEditor'

type Editing = { mode: 'list' } | { mode: 'edit'; id: string | null; key: number }

export function AgentsPage({ onGoToProviders }: { onGoToProviders: () => void }) {
  const [agents, setAgents] = useState<Agent[] | null>(null)
  const [filter, setFilter] = useState<AgentStatus | ''>('')
  const [editing, setEditing] = useState<Editing>({ mode: 'list' })
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    if (editing.mode !== 'list') return
    let active = true
    listAgents(filter || undefined).then(
      (a) => active && setAgents(a),
      (err: unknown) => active && setError(toFormErrors(err).message),
    )
    return () => {
      active = false
    }
  }, [filter, editing.mode])

  if (editing.mode === 'edit') {
    return (
      <AgentEditor
        key={editing.key}
        agentId={editing.id}
        onSaved={(a) => editing.id !== a.id && setEditing({ ...editing, id: a.id })}
        onRemoved={() => setEditing({ mode: 'list' })}
        onOpen={(id) => setEditing({ mode: 'edit', id, key: Date.now() })}
        onBack={() => setEditing({ mode: 'list' })}
        onGoToProviders={onGoToProviders}
      />
    )
  }

  return (
    <section className="stack">
      <header className="card-header">
        <h2>Agentes</h2>
        <div className="actions">
          <label className="check">
            Status
            <select aria-label="Filtrar por status" value={filter} onChange={(e) => setFilter(e.target.value as AgentStatus | '')}>
              <option value="">Todos</option>
              {Object.entries(statusLabel).map(([v, l]) => (
                <option key={v} value={v}>
                  {l}
                </option>
              ))}
            </select>
          </label>
          <button type="button" onClick={() => setEditing({ mode: 'edit', id: null, key: Date.now() })}>
            Novo agente
          </button>
        </div>
      </header>
      {error && (
        <p role="alert" className="form-error">
          {error}
        </p>
      )}
      {agents === null ? (
        <p>Carregando…</p>
      ) : agents.length === 0 ? (
        <p className="muted">Nenhum agente{filter ? ' com este status' : ''}.</p>
      ) : (
        <ul className="list">
          {agents.map((a) => (
            <li key={a.id} className="card">
              <span>
                <strong>{a.name}</strong>
                <span className="muted">
                  {' '}
                  · {statusLabel[a.status]}
                  {a.published_version ? ` · v${a.published_version}` : ''}
                  {a.published_version && a.has_unpublished_changes ? ' · alterações não publicadas' : ''}
                </span>
              </span>
              <button type="button" className="secondary" onClick={() => setEditing({ mode: 'edit', id: a.id, key: Date.now() })} aria-label={`Abrir ${a.name}`}>
                Abrir
              </button>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
