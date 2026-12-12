import { useEffect, useState, type FormEvent } from 'react'

import {
  createAgent,
  deleteAgent,
  getAgent,
  getAgentTools,
  listTools,
  listVersions,
  listWorkspaces,
  publishAgent,
  setAgentTools,
  transitionAgent,
  updateAgent,
  type Agent,
  type AgentInput,
  type AgentTool,
  type AgentVersion,
  type Tool,
} from '../../services/agents'
import { ApiError } from '../../services/http'
import { listAllModels, type Model } from '../../services/providers'
import { ConfirmButton } from '../../shared/ConfirmButton'
import { noErrors, toFormErrors, type FormErrors } from '../../shared/errors'
import { AgentFiles } from './AgentFiles'
import { ToolsField } from './ToolsField'

type Props = {
  agentId: string | null // null: novo agente
  onSaved: (a: Agent) => void
  onRemoved: () => void
  onOpen: (id: string) => void // abre outro agente (a cópia) em um editor novo
  onBack: () => void
  onGoToProviders: () => void
}

export const statusLabel: Record<Agent['status'], string> = {
  draft: 'Rascunho',
  active: 'Ativo',
  paused: 'Pausado',
  archived: 'Arquivado',
}

const defaultTools: AgentTool[] = [{ name: 'current_time' }, { name: 'memory_search' }]

const sameTools = (a: AgentTool[], b: AgentTool[]) =>
  JSON.stringify([...a].sort((x, y) => x.name.localeCompare(y.name))) ===
  JSON.stringify([...b].sort((x, y) => x.name.localeCompare(y.name)))

export function AgentEditor({ agentId, onSaved, onRemoved, onOpen, onBack, onGoToProviders }: Props) {
  const [agent, setAgent] = useState<Agent | null>(null)
  const [models, setModels] = useState<Model[] | null>(null)
  const [workspaceId, setWorkspaceId] = useState<string | null>(null)
  const [catalog, setCatalog] = useState<Tool[]>([])
  const [tools, setTools] = useState<AgentTool[]>(defaultTools)
  const [savedTools, setSavedTools] = useState<AgentTool[]>(defaultTools)
  const [versions, setVersions] = useState<AgentVersion[]>([])
  const [errors, setErrors] = useState<FormErrors>(noErrors)
  const [stale, setStale] = useState(false)
  const [busy, setBusy] = useState(false)
  const [reload, setReload] = useState(0)
  // Fixo durante a edição: depois de criar, o id vem do agente salvo, sem
  // recarregar o formulário (o que descartaria ferramentas ainda não gravadas).
  const [loadId, setLoadId] = useState(agentId)

  useEffect(() => {
    let active = true
    Promise.all([
      listAllModels(),
      listWorkspaces(),
      listTools(),
      loadId ? getAgent(loadId) : null,
      loadId ? getAgentTools(loadId) : null,
      loadId ? listVersions(loadId) : [],
    ]).then(
      ([m, ws, cat, a, t, v]) => {
        if (!active) return
        setModels(m.filter((x) => x.enabled))
        setWorkspaceId((ws.find((w) => w.is_default) ?? ws[0])?.id ?? null)
        setCatalog(cat)
        setAgent(a)
        if (t) {
          setTools(t.tools)
          setSavedTools(t.tools)
        }
        setVersions(v)
        setStale(false)
        setErrors(noErrors)
      },
      (err: unknown) => active && setErrors(toFormErrors(err)),
    )
    return () => {
      active = false
    }
  }, [loadId, reload])

  async function run(fn: () => Promise<void>) {
    setBusy(true)
    setErrors(noErrors)
    try {
      await fn()
    } catch (err) {
      if (err instanceof ApiError && err.problem?.code === 'stale_revision') setStale(true)
      setErrors(toFormErrors(err))
    } finally {
      setBusy(false)
    }
  }

  function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    const value = (k: string) => String(form.get(k) ?? '').trim()
    const num = (k: string) => Number(value(k))
    const input: AgentInput = {
      workspace_id: agent?.workspace_id ?? workspaceId ?? '',
      name: value('name'),
      description: value('description'),
      role: value('role'),
      personality: value('personality'),
      instructions: value('instructions'),
      objectives: value('objectives')
        .split('\n')
        .map((o) => o.trim())
        .filter(Boolean),
      model_id: value('model_id'),
      fallback_model_id: value('fallback_model_id') || null,
      autonomy_level: value('autonomy_level') as AgentInput['autonomy_level'],
      generation: value('temperature') ? { temperature: num('temperature') } : {},
      limits: {
        max_iterations: num('max_iterations'),
        max_tool_calls: num('max_tool_calls'),
        max_total_tokens: num('max_total_tokens'),
        max_cost_usd: value('max_cost_usd'),
        timeout_seconds: num('timeout_seconds'),
      },
    }
    void run(async () => {
      let saved = agent ? await updateAgent(agent.id, agent.draft_revision, input) : await createAgent(input)
      // Registra o agente já salvo antes das ferramentas: se elas forem
      // recusadas, salvar de novo atualiza este agente em vez de criar outro.
      setAgent(saved)
      onSaved(saved)
      // Ferramentas têm endpoint próprio; cada gravação avança a revisão.
      if (!sameTools(tools, savedTools)) {
        const t = await setAgentTools(saved.id, saved.draft_revision, tools)
        setSavedTools(t.tools)
        saved = { ...saved, draft_revision: t.draft_revision ?? saved.draft_revision + 1, has_unpublished_changes: true }
      }
      setAgent(saved)
      onSaved(saved)
    })
  }

  if (models === null) {
    return errors.message ? <p role="alert" className="form-error">{errors.message}</p> : <p>Carregando…</p>
  }
  if (models.length === 0) {
    return (
      <section className="card">
        <p>Para criar um agente, cadastre antes um provedor e pelo menos um modelo ativo.</p>
        <div className="actions">
          <button type="button" onClick={onGoToProviders}>
            Ir para Provedores
          </button>
          <button type="button" className="secondary" onClick={onBack}>
            Voltar
          </button>
        </div>
      </section>
    )
  }

  const a = agent
  const limits = a?.limits
  const fieldError = (name: string) =>
    errors.fields[name] && <small className="field-error">{errors.fields[name]}</small>
  const modelOptions = models.map((m) => (
    <option key={m.id} value={m.id}>
      {m.display_name || m.name}
    </option>
  ))

  return (
    <section className="stack">
      <header className="card-header">
        <div>
          <h2>{a ? a.name : 'Novo agente'}</h2>
          {a && (
            <p className="muted" role="status">
              Status: {statusLabel[a.status]}
              {a.published_version ? ` · versão publicada ${a.published_version}` : ' · nunca publicado'}
              {a.has_unpublished_changes && a.published_version ? ' · há alterações não publicadas' : ''}
            </p>
          )}
        </div>
        <button type="button" className="secondary" onClick={onBack}>
          Voltar
        </button>
      </header>

      {stale && (
        <p role="alert" className="form-error">
          O agente foi alterado em outra aba ou sessão.{' '}
          <button
            type="button"
            className="secondary"
            onClick={() => {
              setLoadId(agent?.id ?? loadId)
              setReload((n) => n + 1)
            }}
          >
            Recarregar
          </button>
        </p>
      )}

      <form className="card" onSubmit={save} noValidate key={reload}>
        <label className="field">
          <span>Nome</span>
          <input name="name" defaultValue={a?.name} aria-invalid={!!errors.fields.name} />
          {fieldError('name')}
        </label>
        <label className="field">
          <span>Descrição</span>
          <input name="description" defaultValue={a?.description} />
          {fieldError('description')}
        </label>
        <div className="row">
          <label className="field">
            <span>Papel</span>
            <input name="role" defaultValue={a?.role} placeholder="Ex.: atendente de suporte" />
            {fieldError('role')}
          </label>
          <label className="field">
            <span>Autonomia</span>
            <select name="autonomy_level" defaultValue={a?.autonomy_level ?? 'assistant'} aria-describedby="autonomy-help">
              <option value="assistant">Assistente: pede aprovação para escrever</option>
              <option value="assisted">Assistido: pede aprovação para escrever</option>
              <option value="controlled_autonomous">Autonomia controlada: escreve sozinho, pede para apagar</option>
              <option value="proactive">Proativo: escreve e apaga sozinho</option>
            </select>
          </label>
        </div>
        <p id="autonomy-help" className="muted">
          Ler e consultar é sempre automático. Ações irreversíveis fora da plataforma sempre pedem a sua aprovação. Os
          pedidos aparecem na conversa e na aba Aprovações.
        </p>
        <label className="field">
          <span>Personalidade</span>
          <textarea name="personality" rows={2} defaultValue={a?.personality} />
          {fieldError('personality')}
        </label>
        <label className="field">
          <span>Instruções</span>
          <textarea name="instructions" rows={6} defaultValue={a?.instructions} aria-invalid={!!errors.fields.instructions} />
          {fieldError('instructions')}
        </label>
        <label className="field">
          <span>Objetivos (um por linha)</span>
          <textarea name="objectives" rows={3} defaultValue={a?.objectives?.join('\n')} />
          {fieldError('objectives')}
        </label>
        <div className="row">
          <label className="field">
            <span>Modelo</span>
            <select name="model_id" defaultValue={a?.model_id ?? models[0]?.id}>
              {modelOptions}
            </select>
            {fieldError('model_id')}
          </label>
          <label className="field">
            <span>Modelo reserva</span>
            <select name="fallback_model_id" defaultValue={a?.fallback_model_id ?? ''}>
              <option value="">Nenhum</option>
              {modelOptions}
            </select>
            {fieldError('fallback_model_id')}
          </label>
          <label className="field">
            <span>Temperatura</span>
            <input name="temperature" type="number" step="0.1" min={0} max={2} defaultValue={a?.generation?.temperature} />
            {fieldError('generation.temperature')}
          </label>
        </div>
        <div className="row">
          <label className="field">
            <span>Máx. iterações</span>
            <input name="max_iterations" type="number" defaultValue={limits?.max_iterations ?? 10} />
            {fieldError('limits.max_iterations')}
          </label>
          <label className="field">
            <span>Máx. chamadas de ferramentas</span>
            <input name="max_tool_calls" type="number" defaultValue={limits?.max_tool_calls ?? 20} />
            {fieldError('limits.max_tool_calls')}
          </label>
          <label className="field">
            <span>Máx. tokens por execução</span>
            <input name="max_total_tokens" type="number" defaultValue={limits?.max_total_tokens ?? 200000} />
            {fieldError('limits.max_total_tokens')}
          </label>
          <label className="field">
            <span>Custo máx. (US$)</span>
            <input name="max_cost_usd" defaultValue={limits?.max_cost_usd ?? '0.50'} />
            {fieldError('limits.max_cost_usd')}
          </label>
          <label className="field">
            <span>Tempo limite (s)</span>
            <input name="timeout_seconds" type="number" defaultValue={limits?.timeout_seconds ?? 300} />
            {fieldError('limits.timeout_seconds')}
          </label>
        </div>

        <ToolsField catalog={catalog} value={tools} onChange={setTools} errors={errors.fields} />

        {errors.message && !stale && (
          <p role="alert" className="form-error">
            {errors.message}
          </p>
        )}
        <div className="actions">
          <button type="submit" disabled={busy || a?.status === 'archived'}>
            Salvar rascunho
          </button>
        </div>
      </form>

      {a && (
        <Actions
          agent={a}
          busy={busy}
          run={run}
          onChanged={(x) => {
            setAgent(x)
            onSaved(x)
          }}
          onPublished={(v) => setVersions((all) => [v, ...all])}
          onDuplicated={(copy) => onOpen(copy.id)}
          onRemoved={onRemoved}
        />
      )}

      {a && <AgentFiles agentId={a.id} />}

      {versions.length > 0 && (
        <section className="card">
          <h3>Versões publicadas</h3>
          <ul className="list">
            {versions.map((v) => (
              <li key={v.id}>
                <span>
                  Versão {v.version} · {new Date(v.published_at).toLocaleString('pt-BR')}
                  {v.notes ? ` · ${v.notes}` : ''}
                </span>
              </li>
            ))}
          </ul>
        </section>
      )}
    </section>
  )
}

type ActionsProps = {
  agent: Agent
  busy: boolean
  run: (fn: () => Promise<void>) => Promise<void>
  onChanged: (a: Agent) => void
  onPublished: (v: AgentVersion) => void
  onDuplicated: (copy: Agent) => void
  onRemoved: () => void
}

function Actions({ agent, busy, run, onChanged, onPublished, onDuplicated, onRemoved }: ActionsProps) {
  const [notes, setNotes] = useState('')
  const archived = agent.status === 'archived'

  return (
    <section className="card stack" aria-label="Ações">
      <h3>Publicação e status</h3>
      {!archived && agent.has_unpublished_changes && (
        <div className="actions">
          <input aria-label="Notas da versão" placeholder="Notas da versão (opcional)" value={notes} onChange={(e) => setNotes(e.target.value)} />
          <button
            type="button"
            disabled={busy}
            onClick={() =>
              void run(async () => {
                const v = await publishAgent(agent.id, notes)
                setNotes('')
                onPublished(v)
                onChanged(await getAgent(agent.id))
              })
            }
          >
            Publicar versão {(agent.published_version ?? 0) + 1}
          </button>
        </div>
      )}
      <div className="actions">
        {!archived && agent.status !== 'active' && agent.published_version && (
          <button type="button" disabled={busy} onClick={() => void run(async () => onChanged(await transitionAgent(agent.id, 'activate')))}>
            Ativar
          </button>
        )}
        {agent.status === 'active' && (
          <button type="button" disabled={busy} onClick={() => void run(async () => onChanged(await transitionAgent(agent.id, 'pause')))}>
            Pausar
          </button>
        )}
        <button
          type="button"
          className="secondary"
          disabled={busy}
          onClick={() => void run(async () => onDuplicated(await transitionAgent(agent.id, 'duplicate')))}
        >
          Duplicar
        </button>
        {!archived &&
          (agent.published_version ? (
            <ConfirmButton label="Arquivar" onConfirm={() => run(async () => onChanged(await transitionAgent(agent.id, 'archive')))} />
          ) : (
            <ConfirmButton
              label="Excluir"
              onConfirm={() =>
                run(async () => {
                  await deleteAgent(agent.id)
                  onRemoved()
                })
              }
            />
          ))}
      </div>
    </section>
  )
}

