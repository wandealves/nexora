import { useState, type FormEvent } from 'react'

import type { ModelInput } from '../../services/providers'
import { noErrors, toFormErrors, type FormErrors } from '../../shared/errors'

type Props = {
  providerId: string
  name: string
  onSubmit: (input: ModelInput) => Promise<void>
  onCancel: () => void
}

/** Cadastro de um modelo a partir da lista devolvida pelo teste de conexão. */
export function ModelForm({ providerId, name, onSubmit, onCancel }: Props) {
  const [errors, setErrors] = useState<FormErrors>(noErrors)
  const [busy, setBusy] = useState(false)

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    const value = (k: string) => String(form.get(k) ?? '')
    setBusy(true)
    setErrors(noErrors)
    try {
      await onSubmit({
        provider_id: providerId,
        name: value('name'),
        display_name: value('display_name') || undefined,
        capabilities: {
          context_window: Number(value('context_window')),
          max_output_tokens: Number(value('max_output_tokens')),
          supports_tools: form.get('supports_tools') === 'on',
          supports_streaming: form.get('supports_streaming') === 'on',
          supports_parallel_tool_calls: false,
          supports_json_mode: false,
          supports_vision: false,
        },
        pricing: {
          input_per_million_usd: value('input_price'),
          output_per_million_usd: value('output_price'),
        },
        enabled: true,
      })
    } catch (err) {
      setErrors(toFormErrors(err))
    } finally {
      setBusy(false)
    }
  }

  const field = (name: string, label: string, defaultValue: string | number, apiField = name, type = 'text') => (
    <label className="field">
      <span>{label}</span>
      <input name={name} type={type} defaultValue={defaultValue} aria-invalid={!!errors.fields[apiField]} />
      {errors.fields[apiField] && <small className="field-error">{errors.fields[apiField]}</small>}
    </label>
  )

  return (
    <form className="card nested" onSubmit={submit} noValidate aria-label={`Adicionar ${name}`}>
      {field('name', 'Modelo', name)}
      {field('display_name', 'Nome de exibição', '')}
      <div className="row">
        {field('context_window', 'Janela de contexto', 8192, 'capabilities.context_window', 'number')}
        {field('max_output_tokens', 'Máximo de saída', 2048, 'capabilities.max_output_tokens', 'number')}
      </div>
      <div className="row">
        {field('input_price', 'Entrada (US$ / 1M tokens)', '0', 'pricing.input_per_million_usd')}
        {field('output_price', 'Saída (US$ / 1M tokens)', '0', 'pricing.output_per_million_usd')}
      </div>
      <label className="check">
        <input type="checkbox" name="supports_tools" /> Suporta ferramentas
      </label>
      <label className="check">
        <input type="checkbox" name="supports_streaming" defaultChecked /> Suporta streaming
      </label>
      {errors.message && (
        <p role="alert" className="form-error">
          {errors.message}
        </p>
      )}
      <div className="actions">
        <button type="submit" disabled={busy}>
          Salvar modelo
        </button>
        <button type="button" className="secondary" onClick={onCancel}>
          Cancelar
        </button>
      </div>
    </form>
  )
}
