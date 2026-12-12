import { useEffect, useState } from 'react'

import {
  createModel,
  deleteModel,
  listModels,
  testProvider,
  toModelInput,
  updateModel,
  type Model,
  type Provider,
  type ProviderTestResult,
} from '../../services/providers'
import { toFormErrors } from '../../shared/errors'
import { ConfirmButton } from '../../shared/ConfirmButton'
import { ModelForm } from './ModelForm'

type Props = {
  provider: Provider
  onEdit: () => void
  onDelete: () => Promise<void>
}

const typeLabel = { openai_compatible: 'Compatível com OpenAI', ollama: 'Ollama' } as const

export function ProviderCard({ provider, onEdit, onDelete }: Props) {
  const [models, setModels] = useState<Model[]>([])
  const [test, setTest] = useState<ProviderTestResult | null>(provider.last_test ?? null)
  const [testing, setTesting] = useState(false)
  const [adding, setAdding] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let active = true
    listModels(provider.id).then(
      (m) => active && setModels(m),
      (err: unknown) => active && setError(toFormErrors(err).message),
    )
    return () => {
      active = false
    }
  }, [provider.id])

  async function runTest() {
    setTesting(true)
    setError(null)
    try {
      setTest(await testProvider(provider.id))
    } catch (err) {
      setError(toFormErrors(err).message)
    } finally {
      setTesting(false)
    }
  }

  async function act(fn: () => Promise<void>) {
    setError(null)
    try {
      await fn()
    } catch (err) {
      setError(toFormErrors(err).message)
    }
  }

  const registered = new Set(models.map((m) => m.name))
  // Os disponíveis vêm do teste mais recente desta tela (ou do último gravado).
  const available = (test?.ok ? (test.available_models ?? []) : []).filter((n) => !registered.has(n))

  return (
    <article className="card" aria-label={provider.name}>
      <header className="card-header">
        <div>
          <h3>{provider.name}</h3>
          <p className="muted">
            {typeLabel[provider.type]} · {provider.base_url} · {provider.has_api_key ? 'com API key' : 'sem API key'}
          </p>
        </div>
        <div className="actions">
          <button type="button" onClick={() => void runTest()} disabled={testing}>
            {testing ? 'Testando…' : 'Testar'}
          </button>
          <button type="button" className="secondary" onClick={onEdit}>
            Editar
          </button>
          <ConfirmButton label="Excluir" onConfirm={() => act(onDelete)} />
        </div>
      </header>

      {test && (
        <p role="status" data-state={test.ok ? 'online' : 'offline'}>
          {test.ok
            ? `Conectado em ${test.latency_ms ?? '?'} ms · ${test.available_models?.length ?? 0} modelo(s) disponível(is)`
            : (test.error_message ?? 'Falha no teste')}
        </p>
      )}
      {error && (
        <p role="alert" className="form-error">
          {error}
        </p>
      )}

      <h4>Modelos cadastrados</h4>
      {models.length === 0 ? (
        <p className="muted">Nenhum modelo cadastrado.</p>
      ) : (
        <ul className="list">
          {models.map((m) => (
            <li key={m.id}>
              <span>
                {m.display_name || m.name}
                {!m.enabled && <em className="muted"> (desativado)</em>}
              </span>
              <span className="actions">
                <button
                  type="button"
                  className="secondary"
                  onClick={() =>
                    void act(async () => {
                      const updated = await updateModel(m.id, { ...toModelInput(m), enabled: !m.enabled })
                      setModels((all) => all.map((x) => (x.id === m.id ? updated : x)))
                    })
                  }
                >
                  {m.enabled ? 'Desativar' : 'Ativar'}
                </button>
                <ConfirmButton
                  label="Excluir"
                  onConfirm={() =>
                    act(async () => {
                      await deleteModel(m.id)
                      setModels((all) => all.filter((x) => x.id !== m.id))
                    })
                  }
                />
              </span>
            </li>
          ))}
        </ul>
      )}

      {available.length > 0 && (
        <>
          <h4>Disponíveis no provedor</h4>
          <ul className="list">
            {available.map((name) => (
              <li key={name}>
                <span>{name}</span>
                <button type="button" className="secondary" onClick={() => setAdding(name)} aria-label={`Adicionar ${name}`}>
                  Adicionar
                </button>
              </li>
            ))}
          </ul>
        </>
      )}

      {adding && (
        <ModelForm
          key={adding}
          providerId={provider.id}
          name={adding}
          onCancel={() => setAdding(null)}
          onSubmit={async (input) => {
            const created = await createModel(input)
            setModels((all) => [created, ...all])
            setAdding(null)
          }}
        />
      )}
    </article>
  )
}
