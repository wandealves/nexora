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
| 3 | Agentes: rascunho, versões publicadas, ciclo de vida, ferramentas permitidas | Próxima | |
| 4 | Conversa com streaming: Run no Go → RabbitMQ → engine → SSE | Planejada | |
| 5 | Ferramentas (`current_time`, `http_get`, memórias), tarefas assíncronas e consumo | Planejada | |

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

## Decisões tomadas

| Tema | Decisão |
|------|---------|
| Autenticação | Própria no Go, sem provedor OIDC externo no MVP. Login social e MFA depois, via OIDC. |
| Sessão no navegador | Access token só em memória; refresh token em cookie `HttpOnly`. |
| Endereços internos para provedores | Só os `host:porta` de `PROVIDER_ALLOWED_HOSTS`; fora disso, apenas `https` público. |
| Segredos | Chaves no `.env` por enquanto (`JWT_PRIVATE_KEY`, `CREDENTIALS_KEY`); vault depois. |
| Dimensão dos embeddings | 1024 (pensando no bge-m3), ainda sujeita à escolha do modelo. |
| Versões das dependências | Sempre as estáveis mais recentes, respeitando a trava do pnpm para pacotes recém-publicados. TypeScript em 6.0 enquanto o typescript-eslint não suportar a 7. |

## Em aberto

- **`memory_save` no MVP:** a recomendação é deixá-la disponível e
  desligada por padrão em cada agente. Decidir no plano da fatia 3.
- **Modelo de embeddings:** escolher depois de testar em português.
- **Tecnologia de sandbox:** escolher na Fase 2.
- **LangGraph:** fora do MVP, salvo decisão em contrário.
- **Público inicial e forma de lançamento** (SaaS, self-hosted ou ambos):
  ainda não definidos no documento de produto.
