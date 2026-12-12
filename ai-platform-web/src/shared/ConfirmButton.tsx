import { useState } from 'react'

/** Exclusão em dois cliques, sem diálogo do navegador. */
export function ConfirmButton({ label, onConfirm }: { label: string; onConfirm: () => Promise<void> }) {
  const [armed, setArmed] = useState(false)
  if (!armed) {
    return (
      <button type="button" className="danger" onClick={() => setArmed(true)}>
        {label}
      </button>
    )
  }
  return (
    <span className="actions">
      <button
        type="button"
        className="danger"
        onClick={() => {
          setArmed(false)
          void onConfirm()
        }}
      >
        Confirmar exclusão
      </button>
      <button type="button" className="secondary" onClick={() => setArmed(false)}>
        Cancelar
      </button>
    </span>
  )
}
