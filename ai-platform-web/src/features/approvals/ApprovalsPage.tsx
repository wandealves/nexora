import { useEffect, useState } from 'react'

import { listApprovals, type Approval, type ApprovalStatus } from '../../services/approvals'
import { toFormErrors } from '../../shared/errors'
import { ApprovalCard } from './ApprovalCard'

const statusLabel: Record<ApprovalStatus, string> = {
  pending: 'Pendentes',
  approved: 'Aprovados',
  rejected: 'Recusados',
  expired: 'Vencidos',
  cancelled: 'Cancelados',
}

const dateFmt = new Intl.DateTimeFormat('pt-BR', { dateStyle: 'short', timeStyle: 'short' })

/** Approval Center: ações de risco que os agentes pediram para fazer. */
export function ApprovalsPage({ onChanged }: { onChanged?: () => void }) {
  const [status, setStatus] = useState<ApprovalStatus>('pending')
  const [items, setItems] = useState<Approval[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [version, setVersion] = useState(0)

  useEffect(() => {
    let active = true
    listApprovals(status).then(
      (r) => {
        if (!active) return
        setItems(r.items)
        setError(null)
      },
      (err: unknown) => active && setError(toFormErrors(err).message),
    )
    return () => {
      active = false
    }
  }, [status, version])

  function decided(a: Approval, kind: 'approved' | 'rejected') {
    setNotice(kind === 'approved' ? `Aprovado: o agente vai continuar (${a.tool_name}).` : 'Recusado: o agente foi avisado.')
    setVersion((v) => v + 1)
    onChanged?.()
  }

  return (
    <section className="card stack">
      <header className="card-header">
        <div>
          <h2>Aprovações</h2>
          <p className="muted">
            Ações de escrita, exclusão ou comandos que os agentes só fazem com a sua confirmação, conforme a autonomia
            de cada um.
          </p>
        </div>
        <label className="field">
          <span className="sr-only">Situação</span>
          <select aria-label="Situação" value={status} onChange={(e) => setStatus(e.target.value as ApprovalStatus)}>
            {Object.entries(statusLabel).map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
        </label>
      </header>
      {notice && <p className="muted">{notice}</p>}
      {error && (
        <p role="alert" className="form-error">
          {error}
        </p>
      )}
      {items?.length === 0 && (
        <p className="muted">{status === 'pending' ? 'Nenhum pedido esperando por você.' : 'Nada por aqui.'}</p>
      )}
      {status === 'pending' ? (
        items?.map((a) => <ApprovalCard key={a.id} approval={a} onDecided={(k) => decided(a, k)} />)
      ) : (
        <ul className="list">
          {items?.map((a) => (
            <li key={a.id}>
              <span>
                <strong>{a.tool_name}</strong> · {a.agent_name} · {dateFmt.format(new Date(a.created_at))}
                {a.reason ? <span className="muted"> · motivo: {a.reason}</span> : null}
              </span>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
