import { useCallback, useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'

import {
  archiveConversation,
  getConversation,
  getRun,
  isFinal,
  listMessages,
  sendMessage,
  stopConversation,
  subscribe,
  type Conversation,
  type ConversationEvent,
  type Message,
  type Run,
  type RunStatus,
} from '../../services/conversations'
import { listApprovals } from '../../services/approvals'
import { ApiError } from '../../services/http'
import { ApprovalCard, type ApprovalRequest } from '../approvals/ApprovalCard'
import { toFormErrors } from '../../shared/errors'
import { runErrorMessage, toolLabel } from './runErrors'

type ActiveRun = { id: string; status: RunStatus }
/** Texto da resposta em andamento; tail = começou a ser recebido no meio. */
type Partial = { runId: string; text: string; tail: boolean }
type Pending = { content: string; key: string }
/** Ferramenta chamada pelo agente na resposta em andamento. */
type ToolLine = { runId: string; id: string; name: string; done: boolean; ok: boolean; summary: string }

const newKey = () => crypto.randomUUID()

type Loaded = { c: Conversation; msgs: Message[]; r: Run | null }

async function load(id: string): Promise<Loaded> {
  const [c, msgs] = await Promise.all([getConversation(id), listMessages(id)])
  return { c, msgs, r: c.active_run_id ? await getRun(c.active_run_id) : null }
}

export function ChatView({ conversationId, onBack }: { conversationId: string; onBack: () => void }) {
  const [conv, setConv] = useState<Conversation | null>(null)
  const [messages, setMessages] = useState<Message[] | null>(null)
  const [run, setRun] = useState<ActiveRun | null>(null)
  const [partial, setPartial] = useState<Partial | null>(null)
  const [tools, setTools] = useState<ToolLine[]>([])
  // Pedido de aprovação do Run ativo (o Run fica parado até a decisão).
  const [approval, setApproval] = useState<ApprovalRequest | null>(null)
  const [runError, setRunError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [draft, setDraft] = useState('')
  const [sending, setSending] = useState(false)
  const [fatal, setFatal] = useState<string | null>(null)
  // Chave do último envio que falhou por rede: reenviar o mesmo texto a reaproveita.
  const pending = useRef<Pending | null>(null)
  const runRef = useRef<ActiveRun | null>(null)
  useEffect(() => {
    runRef.current = run
  }, [run])
  // Run que parou esperando aprovação nesta tela.
  const waitedRef = useRef<string | null>(null)

  // Aberta com o Run já esperando: busca o pedido pendente dele.
  const waitingRunId = run?.status === 'waiting_for_approval' ? run.id : null
  useEffect(() => {
    if (!waitingRunId) return
    waitedRef.current = waitingRunId
    let active = true
    listApprovals('pending').then(
      (r) => {
        const a = r.items.find((x) => x.run_id === waitingRunId)
        if (active && a) setApproval((cur) => cur ?? a)
      },
      () => {},
    )
    return () => {
      active = false
    }
  }, [waitingRunId])

  /** Aplica conversa, histórico e Run ativo carregados por load(). */
  const apply = useCallback(({ c, msgs, r }: Loaded) => {
    setConv(c)
    setMessages(msgs)
    if (r && !isFinal(r.status)) {
      setRun({ id: r.id, status: r.status })
      setPartial((p) => (p?.runId === r.id ? p : { runId: r.id, text: '', tail: true }))
    } else {
      setRun(null)
      setPartial(null)
    }
  }, [])

  /** Recarrega tudo (após reconexão do stream ou um 409). */
  const refresh = useCallback(() => load(conversationId).then(apply), [conversationId, apply])

  const finish = useCallback(
    async (runId: string, status: RunStatus, code?: string) => {
      setRun(null)
      if (status === 'cancelled') setNotice('Resposta interrompida.')
      else if (status !== 'succeeded') {
        const r = await getRun(runId).catch(() => null)
        setRunError((prev) => prev ?? runErrorMessage(code ?? r?.error_code, r?.error_message))
      }
      // A mensagem final (ou o texto parcial salvo ao interromper) vem do histórico.
      setMessages(await listMessages(conversationId))
      setPartial(null)
      setTools([])
      setApproval(null)
    },
    [conversationId],
  )

  const onEvent = useCallback(
    (ev: ConversationEvent) => {
      const data = ev.data as Record<string, unknown>
      switch (ev.type) {
        case 'run.status_changed': {
          const status = data.status as RunStatus
          if (isFinal(status)) {
            void finish(ev.run_id, status, data.error_code as string | undefined)
            return
          }
          const previous = runRef.current
          setRun({ id: ev.run_id, status })
          // "running" de novo = retomada após queda: a resposta recomeça. Na
          // volta de uma aprovação, o texto já mostrado continua valendo.
          const afterApproval = previous?.id === ev.run_id && previous.status !== 'running'
          if (status === 'running' && !(afterApproval && waitedRef.current === ev.run_id)) {
            setPartial({ runId: ev.run_id, text: '', tail: false })
          }
          if (status === 'waiting_for_approval') waitedRef.current = ev.run_id
          return
        }
        case 'approval.requested':
          setApproval({
            id: String(data.approval_id ?? ''),
            tool_name: String(data.name ?? ''),
            risk: data.risk as ApprovalRequest['risk'],
            arguments: (data.arguments as Record<string, unknown>) ?? {},
          })
          return
        case 'approval.decided':
          setApproval((a) => (a?.id === data.approval_id ? null : a))
          return
        case 'message.delta':
          setPartial((p) =>
            p?.runId === ev.run_id
              ? { ...p, text: p.text + String(data.text ?? '') }
              : { runId: ev.run_id, text: String(data.text ?? ''), tail: runRef.current?.id !== ev.run_id },
          )
          return
        case 'message.completed': {
          const msg = data.message as Message
          setMessages((list) => (list && !list.some((m) => m.id === msg.id) ? [...list, msg] : list))
          setPartial(null)
          setTools([])
          return
        }
        case 'tool.called': {
          const id = String(data.tool_call_id ?? '')
          const name = String(data.name ?? '')
          setTools((list) =>
            list.some((t) => t.id === id)
              ? list
              : [...list.filter((t) => t.runId === ev.run_id), { runId: ev.run_id, id, name, done: false, ok: true, summary: '' }],
          )
          return
        }
        case 'tool.completed': {
          const id = String(data.tool_call_id ?? '')
          const done = { done: true, ok: data.ok === true, summary: String(data.summary ?? '') }
          setTools((list) =>
            list.some((t) => t.id === id)
              ? list.map((t) => (t.id === id ? { ...t, ...done } : t))
              : [...list, { runId: ev.run_id, id, name: String(data.name ?? ''), ...done }],
          )
          return
        }
        case 'run.error':
          setRunError(runErrorMessage(data.code as string, data.message as string))
          return
      }
    },
    [finish],
  )

  useEffect(() => {
    const ctrl = new AbortController()
    load(conversationId).then(
      (data) => !ctrl.signal.aborted && apply(data),
      (err: unknown) =>
        !ctrl.signal.aborted &&
        setFatal(err instanceof ApiError && err.status === 404 ? 'Conversa não encontrada.' : toFormErrors(err).message),
    )
    void subscribe(
      conversationId,
      {
        onEvent,
        onOpen: (reconnected) => {
          if (reconnected) void refresh().catch(() => {})
        },
        onFatal: () => setFatal('Conversa não encontrada.'),
      },
      ctrl.signal,
    )
    return () => ctrl.abort()
  }, [conversationId, apply, refresh, onEvent])

  async function send(e?: FormEvent) {
    e?.preventDefault()
    const content = draft
    if (!content.trim() || sending || run) return
    const key = pending.current?.content === content ? pending.current.key : newKey()
    pending.current = { content, key }
    setSending(true)
    setNotice(null)
    setRunError(null)
    try {
      const res = await sendMessage(conversationId, content, key)
      pending.current = null
      setDraft('')
      setMessages((list) => (list && !list.some((m) => m.id === res.message.id) ? [...list, res.message] : list))
      // O stream pode ter avisado antes da resposta HTTP: não volta o status para trás.
      setRun((cur) => (cur?.id === res.run.id ? cur : { id: res.run.id, status: res.run.status }))
      setPartial((p) => (p?.runId === res.run.id ? p : { runId: res.run.id, text: '', tail: false }))
    } catch (err) {
      if (err instanceof ApiError) {
        pending.current = null
        if (err.problem?.code === 'run_in_progress') void refresh().catch(() => {})
      }
      setNotice(err instanceof ApiError ? toFormErrors(err).message : 'Sem conexão. A mensagem não foi enviada; tente de novo.')
    } finally {
      setSending(false)
    }
  }

  function onKeyDown(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault()
      void send()
    }
  }

  async function stop() {
    try {
      const r = await stopConversation(conversationId)
      if (isFinal(r.status)) void finish(r.id, r.status, r.error_code ?? undefined)
    } catch (err) {
      if (err instanceof ApiError && err.problem?.code === 'no_active_run') void refresh().catch(() => {})
      else setNotice(toFormErrors(err).message)
    }
  }

  async function archive() {
    try {
      setConv(await archiveConversation(conversationId))
    } catch (err) {
      setNotice(toFormErrors(err).message)
    }
  }

  if (fatal) {
    return (
      <section className="card stack">
        <p role="alert" className="form-error">
          {fatal}
        </p>
        <button type="button" className="secondary" onClick={onBack}>
          Voltar
        </button>
      </section>
    )
  }

  const archived = conv?.status === 'archived'
  const busy = run !== null
  return (
    <section className="card stack chat">
      <header className="card-header">
        <div>
          <h2>{conv ? conv.title || 'Sem título' : 'Carregando…'}</h2>
          {conv && <p className="muted">{conv.agent_name}</p>}
        </div>
        <div className="actions">
          {conv && !archived && (
            <button type="button" className="secondary" onClick={() => void archive()} disabled={busy}>
              Arquivar
            </button>
          )}
          <button type="button" className="secondary" onClick={onBack}>
            Voltar
          </button>
        </div>
      </header>

      <ol className="messages" aria-label="Mensagens" aria-live="polite">
        {messages?.map((m) => (
          <li key={m.id} className={`message ${m.role}`}>
            <span className="sr-only">{m.role === 'user' ? 'Você:' : 'Agente:'} </span>
            {m.content}
          </li>
        ))}
        {tools.map((t) => (
          <li key={t.id} className="message tool" data-testid="tool-line">
            {toolLabel(t.name)}
            {t.done ? (t.ok ? ' ✓' : ' — falhou') : '…'}
            {t.done && t.summary ? <span className="muted"> ({t.summary})</span> : null}
          </li>
        ))}
        {partial && (
          <li className="message assistant streaming" aria-busy="true" data-testid="partial">
            <span className="sr-only">Agente: </span>
            {partial.tail && partial.text ? '… ' : ''}
            {partial.text ||
              (run?.status === 'waiting_for_approval'
                ? 'Aguardando a sua aprovação…'
                : run?.status === 'queued'
                  ? 'Na fila…'
                  : 'Pensando…')}
          </li>
        )}
      </ol>

      {approval && run && (
        <ApprovalCard
          approval={approval}
          onDecided={(kind) => {
            setApproval(null)
            setNotice(kind === 'approved' ? null : 'Ação recusada; o agente vai continuar sem ela.')
          }}
        />
      )}

      {runError && (
        <p role="alert" className="form-error">
          {runError}
        </p>
      )}
      {notice && <p className="muted">{notice}</p>}

      {archived ? (
        <p className="muted">Conversa arquivada.</p>
      ) : (
        <form onSubmit={(e) => void send(e)} className="composer">
          <label className="field">
            <span className="sr-only">Mensagem</span>
            <textarea
              aria-label="Mensagem"
              rows={3}
              value={draft}
              placeholder="Escreva uma mensagem (Enter envia, Shift+Enter quebra a linha)"
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={onKeyDown}
            />
          </label>
          <div className="actions">
            {busy ? (
              <button type="button" className="danger" onClick={() => void stop()}>
                Parar
              </button>
            ) : (
              <button type="submit" disabled={sending || !draft.trim() || !conv}>
                Enviar
              </button>
            )}
          </div>
        </form>
      )}
    </section>
  )
}
