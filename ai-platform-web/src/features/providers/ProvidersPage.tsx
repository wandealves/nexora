import { useEffect, useState } from 'react'

import {
  createProvider,
  deleteProvider,
  listProviders,
  updateProvider,
  type Provider,
} from '../../services/providers'
import { toFormErrors } from '../../shared/errors'
import { ProviderCard } from './ProviderCard'
import { ProviderForm } from './ProviderForm'

type Editing = { mode: 'closed' } | { mode: 'new' } | { mode: 'edit'; provider: Provider }

export function ProvidersPage() {
  const [providers, setProviders] = useState<Provider[] | null>(null)
  const [editing, setEditing] = useState<Editing>({ mode: 'closed' })
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let active = true
    listProviders().then(
      (p) => active && setProviders(p),
      (err: unknown) => active && setError(toFormErrors(err).message),
    )
    return () => {
      active = false
    }
  }, [])

  const replace = (p: Provider) => setProviders((all) => (all ?? []).map((x) => (x.id === p.id ? p : x)))

  return (
    <section className="stack">
      <header className="card-header">
        <h2>Provedores de IA</h2>
        {editing.mode === 'closed' && (
          <button type="button" onClick={() => setEditing({ mode: 'new' })}>
            Novo provedor
          </button>
        )}
      </header>

      {error && (
        <p role="alert" className="form-error">
          {error}
        </p>
      )}

      {editing.mode !== 'closed' && (
        <ProviderForm
          key={editing.mode === 'edit' ? editing.provider.id : 'new'}
          provider={editing.mode === 'edit' ? editing.provider : undefined}
          onCancel={() => setEditing({ mode: 'closed' })}
          onSubmit={async (input) => {
            if (editing.mode === 'edit') {
              replace(await updateProvider(editing.provider.id, input))
            } else {
              const created = await createProvider(input)
              setProviders((all) => [created, ...(all ?? [])])
            }
            setEditing({ mode: 'closed' })
          }}
        />
      )}

      {providers === null ? (
        <p>Carregando…</p>
      ) : providers.length === 0 ? (
        <p className="muted">Nenhum provedor cadastrado. Cadastre um para escolher os modelos dos agentes.</p>
      ) : (
        providers.map((p) => (
          <ProviderCard
            // A chave muda quando o provedor é salvo: o card recarrega os
            // modelos e descarta o resultado de teste da configuração anterior.
            key={`${p.id}:${p.updated_at}`}
            provider={p}
            onEdit={() => setEditing({ mode: 'edit', provider: p })}
            onDelete={async () => {
              await deleteProvider(p.id)
              setProviders((all) => (all ?? []).filter((x) => x.id !== p.id))
            }}
          />
        ))
      )}
    </section>
  )
}
