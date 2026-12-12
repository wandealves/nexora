import { useEffect, useState, type FormEvent } from 'react'

import {
  getOrganization,
  getUsage,
  setMonthlyBudget,
  type GroupBy,
  type Organization,
  type UsageSummary,
} from '../../services/billing'
import { noErrors, toFormErrors, type FormErrors } from '../../shared/errors'

const groupLabel: Record<GroupBy, string> = { agent: 'Agente', model: 'Modelo', day: 'Dia' }

/** Datas em UTC (AAAA-MM-DD), como o servidor agrega. */
const iso = (d: Date) => d.toISOString().slice(0, 10)

export function monthRange(now = new Date()) {
  return { from: iso(new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1))), to: iso(now) }
}

const usd = (v: string) => `US$ ${Number(v).toLocaleString('pt-BR', { minimumFractionDigits: 2, maximumFractionDigits: 4 })}`
const int = (n: number) => n.toLocaleString('pt-BR')

export function UsagePage({ isOwner }: { isOwner: boolean }) {
  const [range, setRange] = useState(monthRange)
  const [groupBy, setGroupBy] = useState<GroupBy>('agent')
  const [usage, setUsage] = useState<UsageSummary | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let active = true
    getUsage(range.from, range.to, groupBy).then(
      (u) => {
        if (!active) return
        setUsage(u)
        setError(null)
      },
      (err: unknown) => active && setError(toFormErrors(err).message),
    )
    return () => {
      active = false
    }
  }, [range, groupBy])

  return (
    <section className="stack">
      <h2>Consumo</h2>
      <BudgetCard isOwner={isOwner} />
      <section className="card stack">
        <header className="card-header">
          <h3>Seu consumo</h3>
        </header>
        <div className="row">
          <label className="field">
            De
            <input type="date" value={range.from} onChange={(e) => setRange((r) => ({ ...r, from: e.target.value }))} />
          </label>
          <label className="field">
            Até
            <input type="date" value={range.to} onChange={(e) => setRange((r) => ({ ...r, to: e.target.value }))} />
          </label>
          <label className="field">
            Agrupar por
            <select value={groupBy} onChange={(e) => setGroupBy(e.target.value as GroupBy)}>
              {Object.entries(groupLabel).map(([v, l]) => (
                <option key={v} value={v}>
                  {l}
                </option>
              ))}
            </select>
          </label>
        </div>
        {error && (
          <p role="alert" className="form-error">
            {error}
          </p>
        )}
        {usage === null ? (
          <p>Carregando…</p>
        ) : usage.items.length === 0 ? (
          <p className="muted">Nenhum consumo no período.</p>
        ) : (
          <table className="data" aria-label="Consumo">
            <thead>
              <tr>
                <th>{groupLabel[usage.group_by]}</th>
                <th className="num">Execuções</th>
                <th className="num">Tokens de entrada</th>
                <th className="num">Tokens de saída</th>
                <th className="num">Custo</th>
              </tr>
            </thead>
            <tbody>
              {usage.items.map((it) => (
                <tr key={it.key}>
                  <td>{it.label || it.key}</td>
                  <td className="num">{int(it.runs)}</td>
                  <td className="num">{int(it.input_tokens)}</td>
                  <td className="num">{int(it.output_tokens)}</td>
                  <td className="num">{usd(it.cost_usd)}</td>
                </tr>
              ))}
            </tbody>
            <tfoot>
              <tr>
                <th>Total</th>
                <th className="num">{int(usage.totals.runs)}</th>
                <th className="num">{int(usage.totals.input_tokens)}</th>
                <th className="num">{int(usage.totals.output_tokens)}</th>
                <th className="num" data-testid="usage-total">
                  {usd(usage.totals.cost_usd)}
                </th>
              </tr>
            </tfoot>
          </table>
        )}
      </section>
    </section>
  )
}

function BudgetCard({ isOwner }: { isOwner: boolean }) {
  const [org, setOrg] = useState<Organization | null>(null)
  const [editing, setEditing] = useState(false)
  const [value, setValue] = useState('')
  const [errors, setErrors] = useState<FormErrors>(noErrors)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    let active = true
    getOrganization().then(
      (o) => active && setOrg(o),
      (err: unknown) => active && setErrors(toFormErrors(err)),
    )
    return () => {
      active = false
    }
  }, [])

  async function save(next: string | null) {
    setBusy(true)
    setErrors(noErrors)
    try {
      setOrg(await setMonthlyBudget(next))
      setEditing(false)
    } catch (err) {
      setErrors(toFormErrors(err))
    } finally {
      setBusy(false)
    }
  }

  function submit(e: FormEvent) {
    e.preventDefault()
    void save(value.trim().replace(',', '.'))
  }

  const spent = Number(org?.month_spend_usd ?? 0)
  const budget = org?.monthly_budget_usd != null ? Number(org.monthly_budget_usd) : null
  const pct = budget ? Math.min(100, (spent / budget) * 100) : 0
  return (
    <section className="card stack" aria-label="Limite mensal">
      <header className="card-header">
        <h3>Gasto da organização neste mês</h3>
        {isOwner && org && !editing && (
          <button
            type="button"
            className="secondary"
            onClick={() => {
              setValue(org.monthly_budget_usd ?? '')
              setEditing(true)
            }}
          >
            {budget === null ? 'Definir limite' : 'Alterar limite'}
          </button>
        )}
      </header>
      {org === null ? (
        !errors.message && <p>Carregando…</p>
      ) : (
        <>
          <p data-testid="budget-summary">
            <strong>{usd(String(spent))}</strong>
            {budget === null ? ' · sem limite mensal' : ` de ${usd(String(budget))}`}
          </p>
          {budget !== null && (
            <div
              className={`meter${spent >= budget ? ' over' : ''}`}
              role="meter"
              aria-label="Uso do limite mensal"
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={Math.round(pct)}
            >
              <span style={{ width: `${pct}%` }} />
            </div>
          )}
          {budget !== null && spent >= budget && (
            <p role="alert" className="form-error">
              Limite atingido: os agentes da organização não respondem até o próximo mês ou até o limite subir.
            </p>
          )}
          {!isOwner && <p className="muted">Só o dono da organização altera o limite.</p>}
        </>
      )}
      {editing && (
        <form onSubmit={submit} className="row">
          <label className="field">
            Limite mensal (US$)
            <input inputMode="decimal" value={value} onChange={(e) => setValue(e.target.value)} placeholder="50.00" />
            {errors.fields.monthly_budget_usd && <span className="field-error">{errors.fields.monthly_budget_usd}</span>}
          </label>
          <div className="actions">
            <button type="submit" disabled={busy || !value.trim()}>
              Salvar
            </button>
            {budget !== null && (
              <button type="button" className="secondary" disabled={busy} onClick={() => void save(null)}>
                Remover limite
              </button>
            )}
            <button type="button" className="secondary" onClick={() => setEditing(false)}>
              Cancelar
            </button>
          </div>
        </form>
      )}
      {errors.message && (
        <p role="alert" className="form-error">
          {errors.message}
        </p>
      )}
    </section>
  )
}
