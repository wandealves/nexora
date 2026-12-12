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

/** Ferramentas habilitadas no rascunho; http_get pede os domínios permitidos e
 * shell_exec tem as opções do sandbox. */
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

  const shell = (enabled.get('shell_exec')?.config ?? {}) as { network?: boolean; timeout_seconds?: number; memory_mb?: number }

  /** Opções do sandbox; vazio volta ao padrão (sem rede, 60 s, 512 MB). */
  function setShell(patch: Partial<typeof shell>) {
    const next: Record<string, unknown> = { ...shell, ...patch }
    for (const [k, v] of Object.entries(next)) if (v === undefined || v === false) delete next[k]
    onChange(value.map((t) => (t.name === 'shell_exec' ? { name: t.name, config: next } : t)))
  }

  const num = (text: string) => (text.trim() ? Number(text) : undefined)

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
          {tool.name === 'shell_exec' && enabled.has('shell_exec') && (
            <div className="nested stack">
              <label className="check">
                <input
                  type="checkbox"
                  checked={shell.network === true}
                  onChange={(e) => setShell({ network: e.target.checked })}
                />
                <span>Permitir internet no sandbox (sem isso, o comando não acessa a rede)</span>
              </label>
              <div className="row">
                <label className="field">
                  <span>Tempo máximo por comando (s)</span>
                  <input
                    type="number"
                    min={1}
                    max={600}
                    placeholder="60"
                    defaultValue={shell.timeout_seconds ?? ''}
                    onBlur={(e) => setShell({ timeout_seconds: num(e.target.value) })}
                  />
                </label>
                <label className="field">
                  <span>Memória (MB)</span>
                  <input
                    type="number"
                    min={128}
                    max={4096}
                    placeholder="512"
                    defaultValue={shell.memory_mb ?? ''}
                    onBlur={(e) => setShell({ memory_mb: num(e.target.value) })}
                  />
                </label>
              </div>
            </div>
          )}
        </div>
      ))}
      {toolError && <small className="field-error">{toolError}</small>}
    </fieldset>
  )
}
