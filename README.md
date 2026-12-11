# Nexora

**AI Agent Platform** · *Build. Connect. Automate.*

Uma plataforma para criar, conectar, orquestrar e gerenciar agentes inteligentes.

## Documentação

- [Documento do produto](docs/nexora-documentacao-completa.md)
- [Especificação do Agent Engine](docs/agent-engine-especificacao.md)
- Contrato da API: [`ai-platform-api/api/openapi.yaml`](ai-platform-api/api/openapi.yaml)

## Estrutura

| Pasta | Conteúdo |
|---|---|
| `ai-platform-api/` | Backend Go (control plane): API pública, migrações, RLS |
| `ai-agent-engine/` | Agent Engine em Python (FastAPI) |
| `ai-platform-web/` | Frontend React + TypeScript |
| `infrastructure/` | Docker Compose, scripts do banco e, depois, deploy e monitoramento |

## Ambiente local

Requisitos: Docker com Compose, Go 1.27+, uv, Node 26 e pnpm (para rodar os
projetos fora dos containers).

```bash
make up        # cria .env (troque as senhas) e sobe tudo
make ps        # estado dos serviços
make test      # testes (os de integração Go usam o Postgres do compose)
make lint
make down
```

| Serviço | Endereço |
|---|---|
| Web | http://localhost:3000 |
| API | http://localhost:8080 (`/health`, `/ready`, `/api/v1/...`) |
| Engine | http://localhost:8090 (`/health`, `/ready`) |
| RabbitMQ (painel) | http://localhost:15672 |

Portas ocupadas na sua máquina podem ser trocadas no `.env`
(ex.: `RABBITMQ_PORT=5673`). Para modelos locais: `make up PROFILES=ollama`.

Estado atual: esqueleto. As rotas do MVP estão no contrato e respondem 501
até serem implementadas.

## Licença

MIT
