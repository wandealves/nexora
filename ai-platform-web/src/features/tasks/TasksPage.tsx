import { useEffect, useRef, useState, type FormEvent } from 'react'

import { listAgents, type Agent } from '../../services/agents'
import { isFinal } from '../../services/conversations'
import { ApiError } from '../../services/http'
import {
  cancelTask,
  createTask,
  getTask,
  listTaskExecutions,
  listTasks,
  statusLabel,
  type Run,
  type Task,
} from '../../services/tasks'
import { noErrors, toFormErrors, type FormErrors } from '../../shared/errors'
import { runErrorMessage } from '../conversations/runErrors'

type View = { mode: 'list' } | { mode: 'new' } | { mode: 'detail'; id: string }

const dateFmt = new Intl.DateTimeFormat('pt-BR', { dateStyle: 'short', timeStyle: 'short' })

/** Intervalo da consulta enquanto a tarefa não termina. */
export const POLL_MS = 2000

export function TasksPage({ onGoToAgents, pollMs = POLL_MS }: { onGoToAgents: () => void; pollMs?: number }) {
  const [view, setView] = useState<View>({ mode: 'list' })
  if (view.mode === 'detail') {
    return <TaskDetail key={view.id} id={view.id} pollMs={pollMs} onBack={() => setView({ mode: 'list' })} />
  }
  if (view.mode === 'new') {
    return (
      <NewTask
        onCreated={(t) => setView({ mode: 'detail', id: t.id })}
        onCancel={() => setView({ mode: 'list' })}
        onGoToAgents={onGoToAgents}
      />
    )
  }
  return <TaskList onOpen={(id) => setView({ mode: 'detail', id })} onNew={() => setView({ mode: 'new' })} />
}

function TaskList({ onOpen, onNew }: { onOpen: (id: string) => void; onNew: () => void }) {
  const [items, setItems] = useState<Task[] | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let active = true
    listTasks().then(
      (t) => active && setItems(t),
      (err: unknown) => active && setError(toFormErrors(err).message),
    )
    return () => {
      active = false
    }
  }, [])

  return (
    <section className="stack">
      <header className="card-header">
        <h2>Tarefas</h2>
        <button type="button" onClick={onNew}>
          Nova tarefa
        </button>
      </header>
      {error && (
        <p role="alert" className="form-error">
          {error}
        </p>
      )}
      {items === null ? (
        <p>Carregando…</p>
      ) : items.length === 0 ? (
        <p className="muted">Nenhuma tarefa ainda. Entregue um pedido a um agente e acompanhe o resultado aqui.</p>
      ) : (
        <ul className="list">
          {items.map((t) => (
            <li key={t.id} className="card">
              <span>
                <strong>{t.title || t.input.slice(0, 60)}</strong>
                <span className="muted">
                  {' '}
                  · {t.agent_name} · {statusLabel[t.status]} · {dateFmt.format(new Date(t.created_at))}
                </span>
              </span>
              <button type="button" className="secondary" onClick={() => onOpen(t.id)}>
                Abrir
              </button>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

function NewTask({
  onCreated,
  onCancel,
  onGoToAgents,
}: {
  onCreated: (t: Task) => void
  onCancel: () => void
  onGoToAgents: () => void
}) {
  const [agents, setAgents] = useState<Agent[] | null>(null)
  const [agentId, setAgentId] = useState('')
  const [title, setTitle] = useState('')
  const [input, setInput] = useState('')
  const [errors, setErrors] = useState<FormErrors>(noErrors)
  const [busy, setBusy] = useState(false)
  // Reenviar o mesmo pedido após falha de rede reaproveita a chave.
  const key = useRef<{ body: string; key: string } | null>(null)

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
    const body = { agent_id: agentId, input, ...(title.trim() ? { title: title.trim() } : {}) }
    const sig = JSON.stringify(body)
    if (key.current?.body !== sig) key.current = { body: sig, key: crypto.randomUUID() }
    setBusy(true)
    setErrors(noErrors)
    try {
      onCreated(await createTask(body, key.current.key))
    } catch (err) {
      if (err instanceof ApiError) key.current = null
      setErrors(toFormErrors(err))
      setBusy(false)
    }
  }

  return (
    <section className="card stack">
      <header className="card-header">
        <h2>Nova tarefa</h2>
        <button type="button" className="secondary" onClick={onCancel}>
          Voltar
        </button>
      </header>
      {agents === null ? (
        <p>Carregando…</p>
      ) : agents.length === 0 ? (
        <p>
          Nenhum agente ativo. Publique e ative um agente para entregar tarefas.{' '}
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
                </option>
              ))}
            </select>
          </label>
          <label className="field">
            Título (opcional)
            <input value={title} maxLength={200} onChange={(e) => setTitle(e.target.value)} />
            {errors.fields.title && <span className="field-error">{errors.fields.title}</span>}
          </label>
          <label className="field">
            O que o agente deve fazer
            <textarea rows={6} value={input} onChange={(e) => setInput(e.target.value)} />
            {errors.fields.input && <span className="field-error">{errors.fields.input}</span>}
          </label>
          {errors.message && (
            <p role="alert" className="form-error">
              {errors.message}
            </p>
          )}
          <div className="actions">
            <button type="submit" disabled={busy || !agentId || !input.trim()}>
              Enviar tarefa
            </button>
          </div>
        </form>
      )}
    </section>
  )
}

function TaskDetail({ id, pollMs, onBack }: { id: string; pollMs: number; onBack: () => void }) {
  const [task, setTask] = useState<Task | null>(null)
  const [runs, setRuns] = useState<Run[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [tick, setTick] = useState(0)

  // Consulta a cada pollMs até a tarefa terminar.
  useEffect(() => {
    let active = true
    let timer: ReturnType<typeof setTimeout> | undefined
    getTask(id).then(
      (t) => {
        if (!active) return
        setTask(t)
        if (isFinal(t.status)) {
          listTaskExecutions(id).then((r) => active && setRuns(r), () => {})
        } else {
          timer = setTimeout(() => setTick((n) => n + 1), pollMs)
        }
      },
      (err: unknown) => {
        if (!active) return
        if (err instanceof ApiError && err.status === 404) setError('Tarefa não encontrada.')
        else {
          setNotice(toFormErrors(err).message)
          timer = setTimeout(() => setTick((n) => n + 1), pollMs * 2)
        }
      },
    )
    return () => {
      active = false
      clearTimeout(timer)
    }
  }, [id, pollMs, tick])

  async function cancel() {
    try {
      setTask(await cancelTask(id))
      setNotice('Cancelamento pedido.')
      setTick((n) => n + 1)
    } catch (err) {
      if (err instanceof ApiError && err.problem?.code === 'no_active_run') setTick((n) => n + 1)
      else setNotice(toFormErrors(err).message)
    }
  }

  if (error) {
    return (
      <section className="card stack">
        <p role="alert" className="form-error">
          {error}
        </p>
        <button type="button" className="secondary" onClick={onBack}>
          Voltar
        </button>
      </section>
    )
  }

  const running = task !== null && !isFinal(task.status)
  const run = task?.latest_run
  return (
    <section className="card stack">
      <header className="card-header">
        <div>
          <h2>{task ? task.title || 'Tarefa' : 'Carregando…'}</h2>
          {task && (
            <p className="muted">
              {task.agent_name} · <span data-testid="task-status">{statusLabel[task.status]}</span>
            </p>
          )}
        </div>
        <div className="actions">
          {running && (
            <button type="button" className="danger" onClick={() => void cancel()}>
              Cancelar
            </button>
          )}
          <button type="button" className="secondary" onClick={onBack}>
            Voltar
          </button>
        </div>
      </header>
      {task && (
        <>
          <h3>Pedido</h3>
          <p className="result">{task.input}</p>
          <h3>Resultado</h3>
          {task.result ? (
            <p className="result" data-testid="task-result">
              {task.result}
            </p>
          ) : (
            <p className="muted">{running ? 'O agente está trabalhando…' : 'Sem resultado.'}</p>
          )}
          {run && (task.status === 'failed' || task.status === 'timed_out') && (
            <p role="alert" className="form-error">
              {runErrorMessage(run.error_code, run.error_message)}
            </p>
          )}
        </>
      )}
      {notice && <p className="muted">{notice}</p>}
      {runs && runs.length > 0 && (
        <>
          <h3>Execuções</h3>
          <table className="data">
            <thead>
              <tr>
                <th>Início</th>
                <th>Status</th>
                <th className="num">Tokens</th>
                <th className="num">Custo (US$)</th>
              </tr>
            </thead>
            <tbody>
              {runs.map((r) => (
                <tr key={r.id}>
                  <td>{dateFmt.format(new Date(r.created_at))}</td>
                  <td>{statusLabel[r.status]}</td>
                  <td className="num">{r.usage ? r.usage.input_tokens + r.usage.output_tokens : '—'}</td>
                  <td className="num">{r.usage?.cost_usd ?? '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
    </section>
  )
}
