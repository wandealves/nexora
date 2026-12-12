# Comandos do monorepo. Rode `make help` para a lista.

COMPOSE   := docker compose --env-file .env -f infrastructure/compose/compose.yaml
PROFILES  ?=
UV        := uv
PNPM      := pnpm
TEST_REDIS_ADDR ?= localhost:$(or $(REDIS_PORT),6379)
TEST_DATABASE_URL ?= postgres://nexora:$(shell grep -E '^POSTGRES_PASSWORD=' .env 2>/dev/null | cut -d= -f2-)@localhost:$(or $(POSTGRES_PORT),5432)/nexora?sslmode=disable
envvar = $(shell grep -E '^$(1)=' .env 2>/dev/null | cut -d= -f2-)
TEST_RABBITMQ_URL ?= amqp://nexora:$(call envvar,RABBITMQ_PASSWORD)@localhost:$(or $(call envvar,RABBITMQ_PORT),5672)/

.PHONY: help env up down logs ps migrate gen gen-check lint test test-api test-engine test-web test-runner sandbox-image

help: ## Lista os comandos
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-12s %s\n", $$1, $$2}'

env: ## Cria o .env (se não existir) e gera as chaves que faltarem
	@test -f .env || (cp .env.example .env && chmod 600 .env && echo ".env criado a partir de .env.example: troque as senhas")
	@grep -qE '^JWT_PRIVATE_KEY=.+' .env || ( \
	  sed -i '/^JWT_PRIVATE_KEY=/d' .env && \
	  echo "JWT_PRIVATE_KEY=$$(openssl genpkey -algorithm ed25519 | base64 -w0)" >> .env && \
	  echo "chave JWT Ed25519 gerada no .env")
	@grep -qE '^CREDENTIALS_KEY=.+' .env || ( \
	  sed -i '/^CREDENTIALS_KEY=/d' .env && \
	  echo "CREDENTIALS_KEY=$$(openssl rand -base64 32)" >> .env && \
	  echo "chave AES-256 das credenciais gerada no .env")
	@grep -qE '^ENGINE_CONTEXT_PRIVATE_KEY=.+' .env || ( \
	  sed -i '/^ENGINE_CONTEXT_PRIVATE_KEY=/d; /^ENGINE_CONTEXT_PUBLIC_KEY=/d' .env && \
	  echo "ENGINE_CONTEXT_PRIVATE_KEY=$$(openssl genpkey -algorithm ed25519 | base64 -w0)" >> .env && \
	  echo "chave Ed25519 do context token gerada no .env")
	@grep -qE '^ENGINE_CONTEXT_PUBLIC_KEY=.+' .env || ( \
	  sed -i '/^ENGINE_CONTEXT_PUBLIC_KEY=/d' .env && \
	  echo "ENGINE_CONTEXT_PUBLIC_KEY=$$(grep -E '^ENGINE_CONTEXT_PRIVATE_KEY=' .env | cut -d= -f2- | base64 -d | openssl pkey -pubout | base64 -w0)" >> .env && \
	  echo "chave pública do context token derivada no .env")
	@grep -qE '^RUNNER_TOKEN=.+' .env || ( \
	  sed -i '/^RUNNER_TOKEN=/d' .env && \
	  echo "RUNNER_TOKEN=$$(openssl rand -hex 32)" >> .env && \
	  echo "token do sandbox-runner gerado no .env")
	@grep -qE '^DOCKER_GID=.+' .env || ( \
	  sed -i '/^DOCKER_GID=/d' .env && \
	  echo "DOCKER_GID=$$(stat -c %g /var/run/docker.sock)" >> .env && \
	  echo "grupo do socket do Docker gravado no .env")

sandbox-image: ## Constrói a imagem onde rodam os comandos dos agentes
	docker build -t $(or $(call envvar,SANDBOX_IMAGE),nexora-sandbox:local) infrastructure/sandbox

up: env sandbox-image ## Sobe todo o ambiente (PROFILES=ollama para incluir o Ollama)
	$(COMPOSE) $(if $(PROFILES),--profile $(PROFILES)) up -d --build --wait

down: ## Derruba o ambiente (mantém os volumes)
	$(COMPOSE) --profile ollama down

logs: ## Acompanha os logs
	$(COMPOSE) logs -f

ps: ## Estado dos serviços
	$(COMPOSE) ps

migrate: ## Aplica as migrações no Postgres do compose
	$(COMPOSE) run --rm migrate up

gen: ## Regenera código a partir do OpenAPI e das queries
	cd ai-platform-api && go generate ./...
	cd ai-platform-web && $(PNPM) gen:api

gen-check: gen ## Falha se o código gerado estiver desatualizado
	git diff --exit-code -- ai-platform-api/internal/api/gen ai-platform-api/internal/store ai-platform-web/src/services/api-types.ts

lint: ## Lint de todos os projetos
	cd ai-sandbox-runner && go vet ./... && test -z "$$(gofmt -l .)"
	cd ai-platform-api && go vet ./... && npx -y @redocly/cli@2.91.0 lint api/openapi.yaml --config api/redocly.yaml
	cd ai-agent-engine && $(UV) run ruff check . && $(UV) run ruff format --check . && $(UV) run mypy app tests
	cd ai-platform-web && $(PNPM) lint && $(PNPM) typecheck

test: test-runner test-api test-engine test-web ## Testes de todos os projetos

test-runner: sandbox-image ## Testes do sandbox-runner (inclui isolamento com Docker real)
	cd ai-sandbox-runner && TEST_SANDBOX_IMAGE=$(or $(call envvar,SANDBOX_IMAGE),nexora-sandbox:local) go test -count=1 ./...

test-api: ## Testes Go (integração usa o Postgres do compose)
	cd ai-platform-api && TEST_DATABASE_URL='$(TEST_DATABASE_URL)' TEST_REDIS_ADDR='$(TEST_REDIS_ADDR)' \
	  TEST_RABBITMQ_URL='$(TEST_RABBITMQ_URL)' go test ./...

test-engine: ## Testes do engine (integração usa Postgres, Redis e RabbitMQ do compose)
	cd ai-agent-engine && TEST_DATABASE_URL='$(TEST_DATABASE_URL)' TEST_REDIS_URL='redis://$(TEST_REDIS_ADDR)/0' \
	  TEST_RABBITMQ_URL='$(TEST_RABBITMQ_URL)' $(UV) run pytest

test-web: ## Testes do frontend
	cd ai-platform-web && $(PNPM) test
