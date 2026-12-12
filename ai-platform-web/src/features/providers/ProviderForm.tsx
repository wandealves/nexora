import { useState, type FormEvent } from 'react'

import type { Provider, ProviderInput, ProviderType } from '../../services/providers'
import { noErrors, toFormErrors, type FormErrors } from '../../shared/errors'

const defaults: Record<ProviderType, string> = {
  openai_compatible: 'https://api.openai.com/v1',
  ollama: 'http://ollama:11434',
}

type Props = {
  provider?: Provider
  onSubmit: (input: ProviderInput) => Promise<void>
  onCancel: () => void
}

export function ProviderForm({ provider, onSubmit, onCancel }: Props) {
  const [type, setType] = useState<ProviderType>(provider?.type ?? 'openai_compatible')
  const [errors, setErrors] = useState<FormErrors>(noErrors)
  const [busy, setBusy] = useState(false)

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    const value = (k: string) => String(form.get(k) ?? '')
    const input: ProviderInput = {
      type,
      name: value('name'),
      base_url: value('base_url'),
      timeout_seconds: Number(value('timeout_seconds')),
    }
    // A chave nunca volta do servidor: vazio mantém a atual ao editar.
    const apiKey = value('api_key')
    if (form.get('remove_api_key') === 'on') input.api_key = ''
    else if (apiKey) input.api_key = apiKey

    setBusy(true)
    setErrors(noErrors)
    try {
      await onSubmit(input)
    } catch (err) {
      setErrors(toFormErrors(err))
    } finally {
      setBusy(false)
    }
  }

  const error = (name: string) =>
    errors.fields[name] && <small className="field-error">{errors.fields[name]}</small>

  return (
    <form className="card" onSubmit={submit} noValidate>
      <h3>{provider ? `Editar ${provider.name}` : 'Novo provedor'}</h3>
      <label className="field">
        <span>Tipo</span>
        <select name="type" value={type} onChange={(e) => setType(e.target.value as ProviderType)}>
          <option value="openai_compatible">Compatível com OpenAI</option>
          <option value="ollama">Ollama</option>
        </select>
      </label>
      <label className="field">
        <span>Nome</span>
        <input name="name" defaultValue={provider?.name} required aria-invalid={!!errors.fields.name} />
        {error('name')}
      </label>
      <label className="field">
        <span>URL base</span>
        <input
          name="base_url"
          key={type}
          defaultValue={provider?.base_url ?? defaults[type]}
          required
          aria-invalid={!!errors.fields.base_url}
        />
        {error('base_url')}
      </label>
      <label className="field">
        <span>API key</span>
        <input
          name="api_key"
          type="password"
          autoComplete="off"
          placeholder={provider?.has_api_key ? 'Deixe vazio para manter a atual' : 'Opcional para Ollama'}
          aria-invalid={!!errors.fields.api_key}
        />
        {error('api_key')}
      </label>
      {provider?.has_api_key && (
        <label className="check">
          <input type="checkbox" name="remove_api_key" /> Remover a API key atual
        </label>
      )}
      <label className="field">
        <span>Tempo limite (segundos)</span>
        <input
          name="timeout_seconds"
          type="number"
          min={1}
          max={600}
          defaultValue={provider?.timeout_seconds ?? 60}
          aria-invalid={!!errors.fields.timeout_seconds}
        />
        {error('timeout_seconds')}
      </label>
      {errors.message && (
        <p role="alert" className="form-error">
          {errors.message}
        </p>
      )}
      <div className="actions">
        <button type="submit" disabled={busy}>
          Salvar provedor
        </button>
        <button type="button" className="secondary" onClick={onCancel}>
          Cancelar
        </button>
      </div>
    </form>
  )
}
