import { useState } from 'react'

import { APPROVALS_CHANGED, approve, reject, type Approval } from '../../services/approvals'
import { toFormErrors } from '../../shared/errors'

/** O que o cartão precisa saber do pedido (o evento do chat traz só isto). */
export type ApprovalRequest = Pick<Approval, 'id' | 'tool_name' | 'risk' | 'arguments'> & {
  agent_name?: string
  expires_at?: string
}

const riskLabel: Record<Approval['risk'], string> = {
  read: 'leitura',
  draft: 'rascunho',
  write: 'escrita',
  destructive: 'destrutiva',
  external_irreversible: 'irreversível',
}

/** O que a ferramenta vai fazer, em linguagem simples. */
const actionLabel: Record<string, string> = {
  fs_write: 'Criar ou substituir um arquivo',
  fs_edit: 'Editar um arquivo',
  fs_delete: 'Mover um arquivo para a lixeira',
  shell_exec: 'Rodar um comando no sandbox',
}

// Argumentos longos (conteúdo, comando) aparecem como bloco de texto.
const BLOCK_KEYS = new Set(['content', 'command', 'old_text', 'new_text'])

const argLabel: Record<string, string> = {
  path: 'Arquivo',
  content: 'Conteúdo',
  command: 'Comando',
  old_text: 'Trecho atual',
  new_text: 'Novo trecho',
  timeout_seconds: 'Tempo limite (s)',
}

type Props = {
  approval: ApprovalRequest
  onDecided: (status: 'approved' | 'rejected') => void
}

/** Pedido de aprovação com os argumentos exatos e os botões Aprovar e Recusar. */
export function ApprovalCard({ approval, onDecided }: Props) {
  const [rejecting, setRejecting] = useState(false)
  const [reason, setReason] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  async function decide(kind: 'approved' | 'rejected') {
    setBusy(true)
    setError(null)
    try {
      await (kind === 'approved' ? approve(approval.id) : reject(approval.id, reason))
      window.dispatchEvent(new Event(APPROVALS_CHANGED))
      onDecided(kind)
    } catch (err) {
      setError(toFormErrors(err).message)
    } finally {
      setBusy(false)
    }
  }

  const args = Object.entries(approval.arguments ?? {})
  return (
    <article className="approval stack" aria-label={`Pedido de aprovação: ${approval.tool_name}`}>
      <header>
        <strong>{actionLabel[approval.tool_name] ?? approval.tool_name}</strong>{' '}
        <em className="muted">
          ({approval.tool_name}, {riskLabel[approval.risk]})
        </em>
        {approval.agent_name && <span className="muted"> · {approval.agent_name}</span>}
      </header>
      <dl className="args">
        {args.map(([k, v]) => (
          <div key={k}>
            <dt>{argLabel[k] ?? k}</dt>
            <dd>{BLOCK_KEYS.has(k) ? <pre>{String(v)}</pre> : <code>{String(v)}</code>}</dd>
          </div>
        ))}
      </dl>
      {approval.expires_at && (
        <p className="muted">Vale até {new Date(approval.expires_at).toLocaleString('pt-BR')}.</p>
      )}
      {error && (
        <p role="alert" className="form-error">
          {error}
        </p>
      )}
      {rejecting ? (
        <div className="stack">
          <label className="field">
            <span>Motivo (opcional; o agente vai ler)</span>
            <input value={reason} maxLength={1000} onChange={(e) => setReason(e.target.value)} />
          </label>
          <div className="actions">
            <button type="button" className="danger" disabled={busy} onClick={() => void decide('rejected')}>
              Confirmar recusa
            </button>
            <button type="button" className="secondary" disabled={busy} onClick={() => setRejecting(false)}>
              Voltar
            </button>
          </div>
        </div>
      ) : (
        <div className="actions">
          <button type="button" disabled={busy} onClick={() => void decide('approved')}>
            Aprovar
          </button>
          <button type="button" className="secondary" disabled={busy} onClick={() => setRejecting(true)}>
            Recusar
          </button>
        </div>
      )}
    </article>
  )
}
