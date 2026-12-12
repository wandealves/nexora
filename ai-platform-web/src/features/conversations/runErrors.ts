/** Mensagens em linguagem simples para os códigos de erro de um Run. */
const messages: Record<string, string> = {
  provider_auth_failed: 'O provedor recusou a chave de API. Confira o cadastro do provedor do agente.',
  provider_unavailable: 'O provedor do modelo está indisponível. Tente de novo em instantes.',
  provider_rate_limited: 'O provedor do modelo atingiu o limite de requisições. Tente de novo em instantes.',
  provider_bad_request: 'O provedor recusou a requisição. Confira o modelo configurado no agente.',
  provider_error: 'O provedor do modelo respondeu com erro.',
  provider_response_too_large: 'A resposta do provedor passou do tamanho permitido.',
  model_unavailable: 'O modelo do agente não está disponível. Confira se ele continua ativo.',
  credential_unavailable: 'A chave de API do provedor não está disponível. Cadastre-a de novo.',
  blocked_destination: 'O endereço do provedor não é permitido.',
  context_window_exceeded: 'A conversa ficou longa demais para o modelo. Comece uma nova conversa.',
  budget_exceeded: 'O limite de custo ou de tokens do agente foi atingido.',
  limit_exceeded: 'O agente atingiu um limite de execução.',
  timed_out: 'A resposta demorou demais e foi interrompida.',
  resume_limit: 'A execução foi interrompida várias vezes e não pôde continuar.',
  dispatch_failed: 'Não foi possível iniciar a resposta. Tente de novo.',
  unsupported_snapshot: 'A versão publicada do agente não é compatível. Publique o agente de novo.',
  org_budget_exceeded: 'O limite de gasto mensal da organização foi atingido. Fale com o dono da organização.',
  tool_error_limit: 'As ferramentas do agente falharam várias vezes seguidas. Tente de novo mais tarde.',
  unsafe_resume: 'A execução foi interrompida no meio de uma ação e não pôde ser retomada com segurança.',
  embeddings_unavailable: 'O serviço de memórias está indisponível. Tente de novo em instantes.',
  cancelled: 'A execução foi cancelada.',
  approval_expired: 'O pedido de aprovação venceu sem resposta, e a execução foi encerrada.',
  sandbox_unavailable: 'O sandbox dos agentes está indisponível. Tente de novo em instantes.',
}

/** Descrição curta do que o agente está fazendo com cada ferramenta. */
const toolLabels: Record<string, string> = {
  current_time: 'Consultando a hora',
  http_get: 'Lendo uma página da web',
  memory_search: 'Buscando nas memórias',
  memory_save: 'Salvando uma memória',
  kb_search: 'Buscando na base de conhecimento',
  fs_list: 'Listando arquivos',
  fs_read: 'Lendo um arquivo',
  fs_write: 'Escrevendo um arquivo',
  fs_edit: 'Editando um arquivo',
  fs_delete: 'Movendo um arquivo para a lixeira',
  shell_exec: 'Rodando um comando no sandbox',
}

export const toolLabel = (name: string) => toolLabels[name] ?? `Usando ${name}`

export function runErrorMessage(code: string | null | undefined, fallback?: string | null): string {
  return (code && messages[code]) || fallback || 'A resposta falhou. Tente de novo.'
}
