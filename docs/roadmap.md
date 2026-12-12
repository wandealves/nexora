# Roadmap de implementação do Nexora

Status das entregas do MVP e decisões que não ficam óbvias no código.
Atualizado ao fim de cada fatia. O escopo do produto está em
[nexora-documentacao-completa.md](nexora-documentacao-completa.md) e o do
motor de agentes em [agent-engine-especificacao.md](agent-engine-especificacao.md).

Cada fatia é entregue de ponta a ponta: contrato OpenAPI → backend Go →
banco (com RLS) → web, com testes de isolamento entre organizações e usuários.

## Status

| # | Fatia | Status | Commits principais |
|---|-------|--------|--------------------|
| 0 | Especificação do Agent Engine | Pronta | `98ce8de` |
| 0 | OpenAPI do MVP, migrações com RLS e estrutura do repositório | Pronta | `9423f3b` … `4eec6b1` |
| 1 | Autenticação e tenant | Pronta | `9d9f7a8` … `966cd52` |
| 2 | Provedores e modelos | Pronta | `01c6dcb` … `835f676` |
| 3 | Agentes: rascunho, versões publicadas, ciclo de vida, ferramentas permitidas | Pronta | `7cb7b77` … `6bf3f71` |
| 4 | Conversa com streaming: Run no Go → RabbitMQ → engine → SSE | Pronta | `27f597d` … `7c49f58` |
| 5 | Ferramentas (`current_time`, `http_get`, memórias), tarefas assíncronas, consumo e limite mensal | Pronta | `75c988a` … `ea072a8` |

**MVP completo** (falta só o teste com modelos reais, em "Em aberto").
Depois do MVP: Approval Center, RAG e base de conhecimento, MCP e sandbox
(Fase 2).

## O que cada fatia entregou

### Fatia 0: estrutura
- Monorepo com `ai-platform-api` (Go), `ai-agent-engine` (Python/FastAPI),
  `ai-platform-web` (React + TypeScript) e `infrastructure/compose`.
- Código gerado a partir do OpenAPI (oapi-codegen e openapi-typescript),
  sqlc para as queries e goose para as migrações.
- RLS em todas as tabelas de negócio, por organização e dono. As roles
  `nexora_api` e `nexora_engine` não ignoram o RLS.
- `make up`, `make test`, `make lint`, `make gen-check` e CI no GitHub
  Actions.

### Fatia 1: autenticação e tenant
- Senhas com argon2id e access token JWT EdDSA (Ed25519) de 15 minutos,
  guardado só em memória no navegador.
- Refresh token em cookie `HttpOnly`, `SameSite=Strict`, trocado a cada uso.
  Reusar um token já trocado revoga a sessão inteira.
- Limite de tentativas no Redis para login e cadastro, checagem de `Origin`
  e auditoria dos eventos de sessão.
- No web, o refresh nunca roda duas vezes em paralelo, nem entre abas.

### Fatia 2: provedores e modelos
- API keys cifradas com AES-256-GCM (`internal/platform/secrets`), com AAD
  de organização e credencial e suporte a rotação de chaves.
- Proteção contra SSRF (`internal/platform/egress`): o IP é checado na
  conexão; endereços internos só pela lista `PROVIDER_ALLOWED_HOSTS`.
- CRUD de provedores e modelos, teste de conexão (OpenAI compatível e
  Ollama), paginação por cursor e tela de Provedores no web.

### Fatia 3: agentes
- Rascunho editável (`agents`) e versões publicadas imutáveis
  (`agent_versions`) com snapshot v1, o contrato que o engine executa
  (seção 5.2.1 da spec do engine).
- `If-Match` com `draft_revision` em toda gravação do rascunho; edição em
  outra aba recebe 409 `stale_revision`.
- Ciclo de vida rascunho → ativo ⇄ pausado → arquivado; excluir só agentes
  nunca publicados; duplicar copia rascunho e ferramentas.
- Catálogo fixo de ferramentas (`current_time`, `http_get`,
  `memory_search`, `memory_save`, `kb_search`); risco acima de `draft` é
  recusado.
- Leitura de workspaces e tela de Agentes no web.

### Fatia 4: conversa com streaming
- Go: conversas, histórico, envio de mensagem (mensagem + Run numa
  transação, `Idempotency-Key`, uma execução ativa por conversa), Parar,
  `GET /runs/{id}` e SSE lido do Redis Stream da conversa com
  `Last-Event-ID`.
- Go → engine: comando `run.start` no RabbitMQ com *publisher confirms* e
  context token Ed25519 de chave própria.
- Dispatcher no Go: republica comandos perdidos e Runs com worker morto,
  encerra Runs vencidos ou com retomadas esgotadas.
- Engine: consumidor, worker com lease e heartbeat, checkpoints, retomada,
  limites de iterações, tokens, custo e prazo, kill switches, cancelamento,
  modelo reserva; adaptadores OpenAI compatível e Ollama com streaming;
  credenciais decifradas e egress com as mesmas regras do Go.
- Web: tela Conversas com resposta aparecendo aos poucos, Parar, erros em
  linguagem simples e reconexão do stream.
- Verificado de ponta a ponta no compose com um provedor falso, inclusive
  derrubando o engine no meio de uma resposta (o Run foi retomado e
  concluído).

### Fatia 5: ferramentas, memórias, tarefas e consumo
- Engine: ferramentas oferecidas ao modelo (OpenAI compatível e Ollama, com
  tool calls em streaming), pipeline com autorização reavaliada na
  execução, validação por JSON Schema, timeout, truncagem e redaction;
  `current_time`, `http_get` (só domínios da lista do agente, sem host
  interno), `memory_search`, `memory_save` e `kb_search` (stub).
- Resultados de ferramenta delimitados como conteúdo não confiável; o
  vaivém com ferramentas fica no checkpoint e em `tool_executions`, e a
  conversa guarda só a resposta final.
- Memórias com embeddings da plataforma (bge-m3 no Ollama), deduplicação
  igual no Go e no engine, busca restrita ao usuário e ao agente.
- Tarefas assíncronas: tarefa e Run na mesma transação, comando
  `kind = task`, resultado em `tasks.result`, dispatcher também para Runs
  de tarefa.
- Limite mensal por organização (`monthly_budget_usd`, só o dono altera),
  reserva atômica no Redis antes de cada chamada ao modelo e
  `org_budget_exceeded`; circuit breaker por provedor.
- Context token com escopo `tool:<nome>` por ferramenta publicada.
- Web: ferramentas em uso no chat, telas de Tarefas (com consulta a cada
  2 s), Memórias e Consumo.
- Verificado no compose com o provedor falso (`fake-tools` e `/api/embed`):
  conversa usando `current_time`, agente salvando e encontrando memória,
  tarefa até o resultado, relatório de consumo e limite mensal bloqueando a
  resposta seguinte.

## Decisões tomadas

| Tema | Decisão |
|------|---------|
| Autenticação | Própria no Go, sem provedor OIDC externo no MVP. Login social e MFA depois, via OIDC. |
| Sessão no navegador | Access token só em memória; refresh token em cookie `HttpOnly`. |
| Endereços internos para provedores | Só os `host:porta` de `PROVIDER_ALLOWED_HOSTS`; fora disso, apenas `https` público. |
| Segredos | Chaves no `.env` por enquanto (`JWT_PRIVATE_KEY`, `CREDENTIALS_KEY`); vault depois. |
| `memory_save` | Disponível no MVP, desligada por padrão em cada agente novo (padrão: `current_time` e `memory_search`). |
| Domínios do `http_get` | Lista `allowed_domains` por agente, na config da ferramenta; sem IPs, portas, `localhost` nem nomes internos. |
| Modelo de versão publicada | `agent_versions` referencia o modelo, que não pode ser excluído enquanto houver versão publicada usando-o. |
| Autonomia no MVP | Só `assistant` e `assisted`; os demais níveis esperam o Approval Center. |
| Embeddings | bge-m3 no Ollama, 1024 dimensões, da plataforma (`EMBEDDINGS_URL`/`EMBEDDINGS_MODEL`), não do provedor do usuário. |
| Eventos do engine para o navegador | Só pelo Redis Stream da conversa (`conv:{id}:events`), lido pelo SSE do Go; o Postgres é a fonte durável. |
| `engine.events` | Não criado: o consumo é lido de `usage_records` e o limite é aplicado pelo engine. Fica para quando houver consumidores reais. |
| Saldo | Limite mensal por organização (vazio = sem limite), alterável só pelo dono; gasto do mês em UTC. |
| Tarefas | Acompanhadas por consulta (`GET /tasks/{id}` a cada 2 s); o stream continua só para conversas. |
| Mensagens de ferramenta | Não vão para `messages`; ficam no checkpoint e em `tool_executions`. |
| Reagendamento de Runs | Feito pelo Go (dispatcher com `runs_needing_dispatch`); o engine não tem reaper. |
| Context token | Chave Ed25519 própria (`ENGINE_CONTEXT_PRIVATE_KEY`); o engine só tem a pública. |
| Interromper resposta | Flag `cancel:{run_id}` no Redis; sem comando `run.cancel`. Run ainda na fila é cancelado pelo Go. |
| Versões das dependências | Sempre as estáveis mais recentes, respeitando a trava do pnpm para pacotes recém-publicados. TypeScript em 6.0 enquanto o typescript-eslint não suportar a 7. |

## Em aberto

- **Teste com modelos reais (feito em 12/12/2026, `qwen3:8b` e `bge-m3` no
  Ollama do compose, só CPU):** funcionaram `current_time` (116 s), salvar
  memória numa conversa e encontrá-la em outra com o bge-m3 (61 s e 74 s),
  e uma tarefa (51 s). Pendências encontradas:
  - o modo de raciocínio do Qwen3 é lento na CPU: uma pergunta com duas
    ferramentas gastou os 1024 tokens de saída raciocinando e passou do
    prazo de 240 s. Avaliar uma opção para desligar o raciocínio
    (`think: false` no Ollama) por modelo, ou limites maiores;
  - numa tarefa, o modelo inventou a data em vez de chamar `current_time`.
    É comportamento do modelo, não da plataforma, mas vale testar modelos
    maiores ou instruções mais firmes.
- **Rotas no web:** a navegação não tem URL própria; recarregar a página
  volta para o início.
- **Workspaces:** criar, renomear e excluir ainda respondem 501; cada
  organização usa o workspace padrão.
- **Circuit breaker:** implementado por contagem de falhas (5 em 60 s), mais
  simples que a proporção por janela descrita na spec.

- **Tecnologia de sandbox:** escolher na Fase 2.
- **LangGraph:** fora do MVP, salvo decisão em contrário.
- **Público inicial e forma de lançamento** (SaaS, self-hosted ou ambos):
  ainda não definidos no documento de produto.
