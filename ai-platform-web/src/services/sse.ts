/** Leitura de Server-Sent Events a partir de um fetch (com Authorization). */

export type SseMessage = { id?: string; event: string; data: string }

/**
 * Lê eventos de um corpo text/event-stream; comentários (": ping") são
 * ignorados. Abortar o signal encerra a leitura.
 */
export async function* readEvents(body: ReadableStream<Uint8Array>, signal?: AbortSignal): AsyncGenerator<SseMessage> {
  const reader = body.getReader()
  const stop = () => void reader.cancel().catch(() => {})
  signal?.addEventListener('abort', stop, { once: true })
  const decoder = new TextDecoder()
  let buffer = ''
  let msg: Partial<SseMessage> & { data?: string } = {}
  try {
    for (;;) {
      const { value, done } = await reader.read()
      if (done) return
      buffer += decoder.decode(value, { stream: true })
      let nl: number
      while ((nl = buffer.search(/\r?\n/)) >= 0) {
        const line = buffer.slice(0, nl)
        buffer = buffer.slice(nl + (buffer[nl] === '\r' ? 2 : 1))
        if (line === '') {
          if (msg.data !== undefined) yield { id: msg.id, event: msg.event ?? 'message', data: msg.data }
          msg = {}
          continue
        }
        if (line.startsWith(':')) continue
        const colon = line.indexOf(':')
        const field = colon < 0 ? line : line.slice(0, colon)
        const val = colon < 0 ? '' : line.slice(colon + 1).replace(/^ /, '')
        if (field === 'id') msg.id = val
        else if (field === 'event') msg.event = val
        else if (field === 'data') msg.data = msg.data === undefined ? val : `${msg.data}\n${val}`
      }
    }
  } finally {
    signal?.removeEventListener('abort', stop)
    reader.releaseLock()
  }
}
