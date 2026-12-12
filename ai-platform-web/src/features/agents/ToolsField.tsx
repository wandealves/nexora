import type { AgentTool, Tool } from '../../services/agents'

const riskLabel: Record<Tool['risk'], string> = {
  read: 'leitura',
  draft: 'rascunho',
  write: 'escrita',
  destructive: 'destrutiva',
  external_irreversible: 'irreversível',
}

type Props = {
  catalog: Tool[]
  value: AgentTool[]
  onChange: (tools: AgentTool[]) => void
  errors: Record<string, string>
}

/** Ferramentas habilitadas no rascunho; http_get pede os domínios permitidos. */
export function ToolsField({ catalog, value, onChange, errors }: Props) {
  const enabled = new Map(value.map((t) => [t.name, t]))
  const domains = (enabled.get('http_get')?.config?.allowed_domains as string[] | undefined) ?? []
  const toolError = Object.entries(errors).find(([k]) => k.startsWith('tools'))?.[1]

  function toggle(name: string, on: boolean) {
    const rest = value.filter((t) => t.name !== name)
    onChange(on ? [...rest, name === 'http_get' ? { name, config: { allowed_domains: [] } } : { name }] : rest)
  }

  function setDomains(text: string) {
    const list = text
      .split(/[\s,]+/)
      .map((d) => d.trim())
      .filter(Boolean)
    onChange(value.map((t) => (t.name === 'http_get' ? { name: t.name, config: { allowed_domains: list } } : t)))
  }

  return (
    <fieldset className="stack">
      <legend>Ferramentas</legend>
      {catalog.map((tool) => (
        <div key={tool.name}>
          <label className="check">
            <input
              type="checkbox"
              checked={enabled.has(tool.name)}
              disabled={!tool.available}
              onChange={(e) => toggle(tool.name, e.target.checked)}
            />
            <span>
              <strong>{tool.name}</strong> <em className="muted">({riskLabel[tool.risk]})</em> · {tool.description}
            </span>
          </label>
          {tool.name === 'http_get' && enabled.has('http_get') && (
            <label className="field nested">
              <span>Domínios permitidos (um por linha; use *.exemplo.com para subdomínios)</span>
              <textarea rows={3} defaultValue={domains.join('\n')} onBlur={(e) => setDomains(e.target.value)} />
            </label>
          )}
        </div>
      ))}
      {toolError && <small className="field-error">{toolError}</small>}
    </fieldset>
  )
}
