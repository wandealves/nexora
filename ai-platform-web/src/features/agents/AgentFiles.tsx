import { useEffect, useRef, useState } from 'react'

import {
  deleteAgentFile,
  listAgentFiles,
  MAX_UPLOAD_BYTES,
  readAgentFile,
  uploadAgentFile,
  type AgentFile,
} from '../../services/agentFiles'
import { ConfirmButton } from '../../shared/ConfirmButton'
import { toFormErrors } from '../../shared/errors'

// Arquivos de texto até este tamanho abrem na própria tela.
const VIEW_LIMIT = 200_000

function size(n: number) {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

/** Pasta de trabalho do agente: o que ele cria e o que você envia para ele. */
export function AgentFiles({ agentId }: { agentId: string }) {
  const [files, setFiles] = useState<AgentFile[] | null>(null)
  const [truncated, setTruncated] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [viewing, setViewing] = useState<{ path: string; text: string } | null>(null)
  const [version, setVersion] = useState(0)
  const input = useRef<HTMLInputElement>(null)

  useEffect(() => {
    let active = true
    listAgentFiles(agentId).then(
      (r) => {
        if (!active) return
        setFiles(r.entries.filter((f) => f.type === 'file'))
        setTruncated(r.truncated)
        setError(null)
      },
      (err: unknown) => active && setError(toFormErrors(err).message),
    )
    return () => {
      active = false
    }
  }, [agentId, version])

  const reload = () => setVersion((v) => v + 1)

  async function act(fn: () => Promise<void>) {
    setError(null)
    try {
      await fn()
    } catch (err) {
      setError(toFormErrors(err).message)
    }
  }

  const view = (f: AgentFile) =>
    act(async () => {
      const blob = await readAgentFile(agentId, f.path)
      setViewing({ path: f.path, text: await blob.slice(0, VIEW_LIMIT).text() })
    })

  const download = (f: AgentFile) =>
    act(async () => {
      const blob = await readAgentFile(agentId, f.path)
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = f.path.split('/').pop() ?? 'arquivo'
      a.click()
      URL.revokeObjectURL(url)
    })

  const upload = (file: File) =>
    act(async () => {
      if (file.size > MAX_UPLOAD_BYTES) throw new Error('O arquivo passa de 10 MB.')
      await uploadAgentFile(agentId, file.name, file)
      reload()
    })

  return (
    <section className="card stack" aria-label="Arquivos do agente">
      <header className="card-header">
        <div>
          <h3>Arquivos</h3>
          <p className="muted">
            A pasta de trabalho do agente. Ele lê, escreve e roda comandos só aqui, num sandbox isolado.
          </p>
        </div>
        <div className="actions">
          <button type="button" className="secondary" onClick={reload}>
            Atualizar
          </button>
          <button type="button" className="secondary" onClick={() => input.current?.click()}>
            Enviar arquivo
          </button>
          <input
            ref={input}
            type="file"
            hidden
            aria-label="Arquivo para enviar"
            onChange={(e) => {
              const f = e.target.files?.[0]
              e.target.value = ''
              if (f) void upload(f)
            }}
          />
        </div>
      </header>
      {error && (
        <p role="alert" className="form-error">
          {error}
        </p>
      )}
      {files?.length === 0 && <p className="muted">A pasta está vazia.</p>}
      <ul className="list files">
        {files?.map((f) => (
          <li key={f.path}>
            <span>
              <code>{f.path}</code> <span className="muted">({size(f.size)})</span>
            </span>
            <span className="actions">
              <button type="button" className="secondary" onClick={() => void view(f)}>
                Ver
              </button>
              <button type="button" className="secondary" onClick={() => void download(f)}>
                Baixar
              </button>
              <ConfirmButton
                label="Excluir"
                confirmLabel="Mover para a lixeira"
                onConfirm={() =>
                  act(async () => {
                    await deleteAgentFile(agentId, f.path)
                    if (viewing?.path === f.path) setViewing(null)
                    reload()
                  })
                }
              />
            </span>
          </li>
        ))}
      </ul>
      {truncated && <p className="muted">Mostrando só os primeiros arquivos.</p>}
      {viewing && (
        <section className="stack" aria-label={`Conteúdo de ${viewing.path}`}>
          <header className="card-header">
            <strong>{viewing.path}</strong>
            <button type="button" className="secondary" onClick={() => setViewing(null)}>
              Fechar
            </button>
          </header>
          <pre className="result file-view">{viewing.text}</pre>
        </section>
      )}
    </section>
  )
}
