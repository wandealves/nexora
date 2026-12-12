import { useEffect, useState, type FormEvent } from 'react'

import { listAgents, type Agent } from '../../services/agents'
import { createConversation, listConversations, type Conversation } from '../../services/conversations'
import { noErrors, toFormErrors, type FormErrors } from '../../shared/errors'
import { ChatView } from './ChatView'

type View = { mode: 'list' } | { mode: 'new' } | { mode: 'chat'; id: string }

export function ConversationsPage({ onGoToAgents }: { onGoToAgents: () => void }) {
  const [view, setView] = useState<View>({ mode: 'list' })

  if (view.mode === 'chat') {
    return <ChatView key={view.id} conversationId={view.id} onBack={() => setView({ mode: 'list' })} />
  }
  if (view.mode === 'new') {
    return (
      <NewConversation
        onCreated={(c) => setView({ mode: 'chat', id: c.id })}
        onCancel={() => setView({ mode: 'list' })}
        onGoToAgents={onGoToAgents}
      />
    )
  }
  return <ConversationList onOpen={(id) => setView({ mode: 'chat', id })} onNew={() => setView({ mode: 'new' })} />
}

const dateFmt = new Intl.DateTimeFormat('pt-BR', { dateStyle: 'short', timeStyle: 'short' })

function ConversationList({ onOpen, onNew }: { onOpen: (id: string) => void; onNew: () => void }) {
  const [items, setItems] = useState<Conversation[] | null>(null)
  const [archived, setArchived] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let active = true
    listConversations(archived ? 'archived' : 'active').then(
      (c) => active && setItems(c),
      (err: unknown) => active && setError(toFormErrors(err).message),
    )
    return () => {
      active = false
    }
  }, [archived])

  return (
    <section className="stack">
      <header className="card-header">
        <h2>Conversas</h2>
        <div className="actions">
          <label className="check">
            <input type="checkbox" checked={archived} onChange={(e) => setArchived(e.target.checked)} />
            Arquivadas
          </label>
          <button type="button" onClick={onNew}>
            Nova conversa
          </button>
        </div>
      </header>
      {error && (
        <p role="alert" className="form-error">
          {error}
        </p>
      )}
      {items === null ? (
        <p>Carregando…</p>
      ) : items.length === 0 ? (
        <p className="muted">{archived ? 'Nenhuma conversa arquivada.' : 'Nenhuma conversa ainda.'}</p>
      ) : (
        <ul className="list">
          {items.map((c) => (
            <li key={c.id} className="card">
              <span>
                <strong>{c.title || 'Sem título'}</strong>
                <span className="muted">
                  {' '}
                  · {c.agent_name}
                  {c.last_message_at ? ` · ${dateFmt.format(new Date(c.last_message_at))}` : ''}
                  {c.active_run_id ? ' · respondendo…' : ''}
                </span>
              </span>
              <button type="button" className="secondary" onClick={() => onOpen(c.id)}>
                Abrir
              </button>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

function NewConversation({
  onCreated,
  onCancel,
  onGoToAgents,
}: {
  onCreated: (c: Conversation) => void
  onCancel: () => void
  onGoToAgents: () => void
}) {
  const [agents, setAgents] = useState<Agent[] | null>(null)
  const [agentId, setAgentId] = useState('')
  const [title, setTitle] = useState('')
  const [errors, setErrors] = useState<FormErrors>(noErrors)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    let active = true
    listAgents('active').then(
      (a) => {
        if (!active) return
        setAgents(a)
        setAgentId((cur) => cur || a[0]?.id || '')
      },
      (err: unknown) => active && setErrors(toFormErrors(err)),
    )
    return () => {
      active = false
    }
  }, [])

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setErrors(noErrors)
    try {
      onCreated(await createConversation(agentId, title.trim()))
    } catch (err) {
      setErrors(toFormErrors(err))
      setBusy(false)
    }
  }

  return (
    <section className="card stack">
      <header className="card-header">
        <h2>Nova conversa</h2>
        <button type="button" className="secondary" onClick={onCancel}>
          Voltar
        </button>
      </header>
      {agents === null ? (
        <p>Carregando…</p>
      ) : agents.length === 0 ? (
        <p>
          Nenhum agente ativo. Publique e ative um agente para conversar.{' '}
          <button type="button" className="secondary" onClick={onGoToAgents}>
            Ir para Agentes
          </button>
        </p>
      ) : (
        <form onSubmit={(e) => void submit(e)}>
          <label className="field">
            Agente
            <select value={agentId} onChange={(e) => setAgentId(e.target.value)}>
              {agents.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.name}
                  {a.published_version ? ` (v${a.published_version})` : ''}
                </option>
              ))}
            </select>
          </label>
          <label className="field">
            Título (opcional)
            <input value={title} maxLength={200} onChange={(e) => setTitle(e.target.value)} />
            {errors.fields.title && <span className="field-error">{errors.fields.title}</span>}
          </label>
          {errors.message && (
            <p role="alert" className="form-error">
              {errors.message}
            </p>
          )}
          <div className="actions">
            <button type="submit" disabled={busy || !agentId}>
              Começar
            </button>
          </div>
        </form>
      )}
    </section>
  )
}
