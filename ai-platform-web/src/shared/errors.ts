import { ApiError } from '../services/http'

export type FormErrors = { message: string | null; fields: Record<string, string> }

export const noErrors: FormErrors = { message: null, fields: {} }

/** Traduz um erro de API para mensagem geral e erros por campo. */
export function toFormErrors(err: unknown): FormErrors {
  if (err instanceof ApiError) {
    return {
      message: err.problem?.detail ?? 'Não foi possível concluir. Tente novamente.',
      fields: Object.fromEntries((err.problem?.errors ?? []).map((f) => [f.field, f.message])),
    }
  }
  return { message: 'Sem conexão com o servidor.', fields: {} }
}
