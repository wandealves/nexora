# Nexora --- Especificação Técnica do Agent Engine

**Versão:** 0.1\
**Data:** 11/12/2026\
**Status:** Rascunho para revisão\
**Idioma:** Português (Brasil)\
**Documento-base:** [nexora-documentacao-completa.md](nexora-documentacao-completa.md) (v1.2)

Convenção: cada item marcado **[MVP]** faz parte da primeira entrega (seção
10.1 do documento-base); **[Posterior]** indica um ponto de extensão já
previsto no desenho, mas implementado depois.

------------------------------------------------------------------------

## 1. Escopo e premissas

O Agent Engine é o serviço Python (FastAPI) que **executa** agentes. Ele não é
dono de cadastro, identidade nem cobrança: recebe do backend Go um pedido de
execução já autorizado, executa o loop do agente e devolve eventos e
resultados.

| Responsabilidade | Backend Go (Control Plane) | Agent Engine (Python) |
|---|---|---|
| Autenticação, sessão, RBAC/ABAC de usuário | Sim | Não (recebe o contexto pronto) |
| Cadastro e versionamento de agentes | Sim | Lê a versão publicada |
| Conversas e mensagens (API pública) | Sim | Produz as mensagens do assistente |
| Cadastro de provedores e credenciais | Sim (vault) | Resolve a credencial no momento da chamada |
| Loop de execução, tool calling, contexto | Não | Sim |
| Model Router e adaptadores | Não | Sim |
| Memória e recuperação | API pública | Armazenamento, busca e uso no contexto |
| Orçamento | Define os limites e o saldo | Mede o consumo e interrompe |
| Tempo real para o cliente (SSE/WebSocket) | Sim | Publica os eventos |
| Billing e FinOps consolidados | Sim | Emite `usage_records` |

Premissas:

-   Fronteira de isolamento = `Organization`; dentro dela, os dados pertencem
    ao `OwnerUserId` (seção 3.5 do documento-base).
-   O MVP não tem aprovação humana. Só ferramentas de risco `read` e `draft`
    podem ser habilitadas.
-   Runtime próprio. LangGraph ou outro framework pode ser usado como
    mecanismo interno substituível, nunca como modelo de domínio.

Fora do escopo desta versão: Workflow Engine visual, multiagente completo,
Computer Use, voz. O desenho deixa pontos de extensão para eles (seções 6, 7
e 9).

------------------------------------------------------------------------

## 2. Glossário

| Termo | Definição |
|---|---|
| Agent | Entidade persistente com identidade, instruções e permissões (MOD-02). |
| AgentVersion | Snapshot imutável e publicado da configuração do agente. O engine só executa versões publicadas. |
| Task | Unidade de trabalho solicitada (mensagem de conversa, tarefa assíncrona, evento). |
| Run | Uma execução de uma Task (`TaskExecution`). Tem estado, limites e orçamento próprios. |
| Step | Uma etapa atômica dentro de um Run: uma chamada ao modelo ou uma chamada de ferramenta. |
| ToolCall | Pedido do modelo para executar uma ferramenta com argumentos. |
| Checkpoint | Estado serializado do Run após um Step, suficiente para retomar. |
| ExecutionContext | Identidade, tenant, escopos e limites com que o Run executa. Emitido pelo Go. |
| Budget | Limites de custo, tokens, tempo, iterações e tool calls de um Run. |
| Lease | Posse temporária de um Run por um worker, renovada por heartbeat. |

------------------------------------------------------------------------

## 3. Arquitetura interna

``` text
               RabbitMQ (comandos)                Redis (deltas, flags)
                     |                                  ^
                     v                                  |
+-----------------------------------------------------------------------+
|                           Agent Engine                                |
|                                                                       |
|  Command Consumer --> Run Worker (loop do agente) --> Event Publisher |
|                          |                                            |
|      +-------------------+-------------------+----------------+       |
|      v                   v                   v                |       |
|  Context Builder     Model Router        Tool Runtime         |       |
|      |                   |                   |                |       |
|      v                   v                   v                v       |
|  Memory Service    Provider Adapters    Policy Engine    Budget Meter |
|                                                                       |
|  Checkpoint Store        Credential Resolver        FastAPI (interno) |
+-----------------------------------------------------------------------+
        |                     |                         |
        v                     v                         v
  PostgreSQL/pgvector   Provedores LLM            OpenTelemetry
```

| Componente | Responsabilidade | Fase |
|---|---|---|
| Command Consumer | Consome `run.start`/`run.cancel`, valida o contexto assinado, deduplica por idempotência. | MVP |
| Run Worker | Executa o loop (seção 7), adquire e renova o lease. | MVP |
| Context Builder | Monta as mensagens para o modelo dentro do orçamento de tokens (seção 10). | MVP |
| Model Router | Escolhe provedor e modelo e aplica fallback (seção 8). | MVP (fixo) |
| Provider Adapters | Traduzem o contrato interno para cada API de provedor. | MVP: OpenAI-compatible e Ollama |
| Tool Runtime | Registro, validação e execução de ferramentas (seção 9). | MVP |
| Policy Engine | Decide se uma ação é permitida (seção 14). | MVP (regras estáticas) |
| Memory Service | Grava e recupera memórias (seção 11). | MVP básico |
| Budget Meter | Reserva e contabiliza consumo e interrompe ao estourar (seção 13). | MVP |
| Checkpoint Store | Persiste o estado após cada Step (seção 12). | MVP |
| Credential Resolver | Busca segredos no vault na hora da chamada, sem expô-los. | MVP |
| Event Publisher | Publica eventos duráveis e deltas de streaming (seção 4). | MVP |

------------------------------------------------------------------------

## 4. Integração Go ↔ Python

### 4.1 Canais

| Canal | Direção | Uso | Garantia |
|---|---|---|---|
| RabbitMQ `engine.commands` (direct, durável) | Go → Engine | `run.start` | At-least-once + idempotência |
| Redis Stream `conv:{conversation_id}:events` | Engine e Go → navegador (via SSE do Go) | Todos os eventos da conversa (seção 4.4), inclusive deltas | Best-effort; `MAXLEN ~1000`, expira em 1 h |
| Redis `cancel:{run_id}` | Go → Engine | Pedido de interrupção (seção 13.2) | Lido a cada Step e durante o streaming |
| Redis `killswitch:*` | Go → Engine | Kill switch (seção 13.4) | Lido a cada Step |
| HTTP interno (FastAPI) | Go → Engine | Health e readiness | Síncrono |
| Postgres `usage_records` | Engine → Go | Consumo e limite mensal | Gravado pelo engine na transação do Step; o Go só lê |

**Decisão da fatia 4: eventos só pelo Redis.** O engine grava todos os
eventos da conversa num único Redis Stream; o SSE do Go
(`GET /conversations/{id}/events`) lê esse stream depois de conferir a
conversa sob RLS, e o `Last-Event-ID` é o ID da entrada no stream. A verdade
durável fica no Postgres: o engine grava a mensagem do assistente,
`task_executions`, `execution_steps`, `checkpoints` e `usage_records`. Se o
stream se perder ou expirar, o cliente recarrega o histórico e
`GET /runs/{id}`, então perder eventos nunca perde a resposta.

**Decisão da fatia 5: sem `engine.events`.** O Go não precisa reagir a
eventos para mostrar consumo nem aplicar o limite mensal: o relatório lê
`usage_records` sob RLS, o gasto da organização vem de `org_month_spend()`
(seção 13.1) e quem reserva contra o limite é o próprio engine. A fila
continua prevista para quando houver consumidores reais (cobrança,
notificações).

O Go também declara a fila `engine.commands` (com os mesmos argumentos do
engine) e publica com *publisher confirms*: comandos enviados com o engine
fora do ar ficam guardados.

### 4.2 Comando `run.start`

``` json
{
  "type": "run.start",
  "command_id": "0b6c...",
  "idempotency_key": "conv:9f2e:msg:41aa",
  "run_id": "7d1a...",
  "task": {
    "kind": "conversation_message",
    "conversation_id": "9f2e...",
    "input_message_id": "41aa..."
  },
  // ou, para tarefa assíncrona: { "kind": "task", "task_id": "5c7e..." }
  "agent_version_id": "c3b0...",
  "context_token": "<JWT assinado pelo Go, curta duração>",
  "limits": {
    "max_iterations": 10,
    "max_tool_calls": 20,
    "max_total_tokens": 200000,
    "max_cost_usd": "0.50",
    "timeout_seconds": 300
  },
  "trace": { "traceparent": "00-..." }
}
```

Na tarefa (`kind = task`, fatia 5), a entrada é lida de `tasks.input` e o
resultado vai para `tasks.result`; não há mensagem nem stream de conversa.
O engine confere no banco que o Run pertence mesmo àquela tarefa (ou
conversa) e ignora o comando se não bater.

### 4.3 Context token

-   JWT EdDSA (Ed25519) assinado pelo Go com uma chave **própria**
    (`ENGINE_CONTEXT_PRIVATE_KEY`), separada da que assina o login: o engine
    só tem a pública (`ENGINE_CONTEXT_PUBLIC_KEY`) e não consegue emitir
    tokens de usuário. `iss = nexora-api`, `aud = nexora-engine`. `make env`
    gera o par.
-   Claims: `org` (OrganizationId), `sub` (OwnerUserId), `run`, `agv`
    (AgentVersionId), `scopes` (um `tool:<nome>` por ferramenta da versão
    publicada, lido do snapshot pelo Go), `exp` (prazo do Run + 2 min), `jti`. Cada republicação do
    comando leva um token novo.
-   O engine **rejeita** o comando se o token for inválido ou expirado, ou se
    `run`/`agv` não baterem com o corpo.
-   `organization_id` e `owner_user_id` usados em **todas** as consultas vêm
    exclusivamente do token. Nada no payload, em mensagens ou na saída do modelo
    altera esses valores.

### 4.4 Eventos

Envelope comum:

``` json
{
  "event_id": "...",
  "type": "run.status_changed",
  "run_id": "...",
  "seq": 12,
  "organization_id": "...",
  "owner_user_id": "...",
  "occurred_at": "2026-12-11T19:00:00Z",
  "data": { }
}
```

| Tipo | Quando |
|---|---|
| `run.status_changed` | Toda transição da máquina de estados |
| `step.started` / `step.completed` | Início e fim de cada Step |
| `message.delta` | Somente no Redis Stream |
| `message.completed` | Mensagem do assistente consolidada |
| `tool.called` / `tool.completed` | Chamada de ferramenta (argumentos e resultado já com redaction) |
| `usage.recorded` | Tokens e custo de cada chamada ao modelo |
| `run.error` | Erro classificado (código, mensagem segura, retryable) |

O consumidor deve ser idempotente por `event_id` e ordenar por `(run_id, seq)`.

**No MVP (fatia 4):** o envelope gravado no stream não leva
`organization_id` nem `owner_user_id` (o stream já é de uma conversa só) e
os tipos emitidos são `run.status_changed` (`{status, error_code?}`),
`message.delta` (`{text, step_id}`), `message.completed` (`{message}`),
`usage.recorded` (`{input_tokens, output_tokens, cost_usd, estimated}`) e
`run.error` (`{code, message, retryable}`). O `seq` por Run fica no Redis
(`run:{run_id}:seq`) para continuar crescendo depois de uma retomada. O Go
também escreve no stream quando ele mesmo muda o status (Run cancelado na
fila, prazo vencido, retomadas esgotadas). Um novo `run.status_changed`
`running` no mesmo Run indica retomada: o cliente descarta o texto parcial
e recomeça.

**Fatia 5:** entram `tool.called` (`{tool_call_id, name, arguments}`, com
redaction) e `tool.completed` (`{tool_call_id, name, ok, summary,
error_code?}`). O `summary` tem no máximo 200 caracteres e nunca traz o
conteúdo de memórias. Runs de tarefa não emitem eventos. `step.*` continua
só no Postgres (`execution_steps`).

------------------------------------------------------------------------

## 5. Contratos de domínio

Implementação em Python com Pydantic v2 para os modelos de dados e
`typing.Protocol` para as interfaces. Expande o exemplo da seção 6.4 do
documento-base.

### 5.1 Contexto

``` python
from datetime import datetime
from decimal import Decimal
from enum import StrEnum
from typing import Any, AsyncIterator, Literal, Protocol
from uuid import UUID
from pydantic import BaseModel, Field


class SecurityContext(BaseModel, frozen=True):
    organization_id: UUID
    owner_user_id: UUID
    scopes: frozenset[str]          # ex.: {"tool:http_get", "memory:read"}
    token_id: str                   # jti, para auditoria


class Limits(BaseModel, frozen=True):
    max_iterations: int
    max_tool_calls: int
    max_total_tokens: int
    max_cost_usd: Decimal
    timeout_seconds: int


class ExecutionContext(BaseModel, frozen=True):
    run_id: UUID
    agent_id: UUID
    agent_version_id: UUID
    conversation_id: UUID | None
    security: SecurityContext
    limits: Limits
    deadline: datetime
    correlation_id: str
    traceparent: str | None = None
```

### 5.2 Modelos

``` python
class Role(StrEnum):
    SYSTEM = "system"
    USER = "user"
    ASSISTANT = "assistant"
    TOOL = "tool"


class ToolCallRequest(BaseModel):
    id: str
    name: str
    arguments: dict[str, Any]


class ChatMessage(BaseModel):
    role: Role
    content: str | None = None
    tool_calls: list[ToolCallRequest] = []
    tool_call_id: str | None = None
    trusted: bool = True            # False para conteúdo externo (seção 10.3)


class ModelCapabilities(BaseModel):
    context_window: int
    max_output_tokens: int
    supports_tools: bool
    supports_streaming: bool
    supports_parallel_tool_calls: bool
    supports_json_mode: bool
    supports_vision: bool = False


class GenerationParams(BaseModel):
    temperature: float | None = None
    top_p: float | None = None
    max_output_tokens: int | None = None
    stop: list[str] = []


class ChatRequest(BaseModel):
    model: str
    messages: list[ChatMessage]
    tools: list["ToolDefinition"] = []
    params: GenerationParams = GenerationParams()
    timeout_seconds: float


class Usage(BaseModel):
    input_tokens: int
    output_tokens: int
    cached_input_tokens: int = 0


class FinishReason(StrEnum):
    STOP = "stop"
    TOOL_CALLS = "tool_calls"
    LENGTH = "length"
    CONTENT_FILTER = "content_filter"


class ChatResponse(BaseModel):
    message: ChatMessage
    finish_reason: FinishReason
    usage: Usage
    provider_request_id: str | None = None


class StreamChunk(BaseModel):
    delta_text: str | None = None
    tool_call_delta: dict[str, Any] | None = None
    finish_reason: FinishReason | None = None
    usage: Usage | None = None      # normalmente só no último chunk


class ModelProvider(Protocol):
    provider_type: str
    async def capabilities(self, model: str) -> ModelCapabilities: ...
    async def generate(self, request: ChatRequest) -> ChatResponse: ...
    def stream(self, request: ChatRequest) -> AsyncIterator[StreamChunk]: ...
    async def health_check(self) -> bool: ...
```

### 5.2.1 Snapshot da versão publicada (v1)

O Go grava em `agent_versions.snapshot` tudo o que o engine precisa para
executar, com os padrões já aplicados; o engine não lê o rascunho
(`agents`) nem recalcula padrões. Não há segredos no snapshot: a credencial
do provedor é lida à parte, pelo `provider_id` do modelo.

``` json
{
  "schema_version": 1,
  "agent_id": "…", "version": 2, "draft_revision": 4,
  "name": "…", "description": "…", "role": "…", "personality": "…",
  "instructions": "…", "objectives": ["…"],
  "autonomy_level": "assistant",
  "model": {"id": "…", "provider_id": "…", "name": "gpt-…",
            "capabilities": {"context_window": 128000, "max_output_tokens": 4096,
                             "supports_tools": true, "supports_streaming": true}},
  "fallback_model": null,
  "generation": {"temperature": null, "top_p": null, "max_output_tokens": 4096},
  "limits": {"max_iterations": 10, "max_tool_calls": 20, "max_total_tokens": 200000,
             "max_cost_usd": "0.50", "timeout_seconds": 300},
  "tools": [{"name": "http_get", "version": "1", "risk": "read",
             "config": {"allowed_domains": ["api.exemplo.com"]}}]
}
```

- `limits` usa os mesmos nomes de `Limits` (seção 5.1).
- `generation.max_output_tokens` já vem limitado pelo teto do modelo.
- O engine recusa um `schema_version` que não conhece (erro não repetível).
- Antes de executar, o engine confere que o modelo ainda existe e está
  ativo; o Go já impede excluir o modelo de uma versão publicada.

### 5.3 Ferramentas

``` python
class RiskLevel(StrEnum):
    READ = "read"
    DRAFT = "draft"
    WRITE = "write"
    DESTRUCTIVE = "destructive"
    EXTERNAL_IRREVERSIBLE = "external_irreversible"


class ToolDefinition(BaseModel):
    name: str                       # ^[a-z][a-z0-9_]{1,63}$
    version: str
    description: str
    input_schema: dict[str, Any]    # JSON Schema (draft 2020-12)
    risk: RiskLevel
    idempotent: bool
    timeout_seconds: float = 30
    max_output_chars: int = 20_000
    required_scopes: frozenset[str] = frozenset()


class ToolResult(BaseModel):
    tool_call_id: str
    ok: bool
    content: str                    # sempre tratado como não confiável
    truncated: bool = False
    error_code: str | None = None
    metadata: dict[str, Any] = {}


class ToolExecutor(Protocol):
    definition: ToolDefinition
    async def execute(
        self, arguments: dict[str, Any], ctx: ExecutionContext
    ) -> ToolResult: ...
```

### 5.4 Memória

``` python
class MemoryType(StrEnum):
    CONVERSATION = "conversation"
    SEMANTIC = "semantic"
    # [Posterior]: working, episodic, procedural, user, shared


class MemoryRecord(BaseModel):
    id: UUID | None = None
    type: MemoryType
    content: str
    agent_id: UUID | None           # None = memória do usuário, visível aos agentes dele
    source: str                     # proveniência: "conversation:<id>", "tool:<name>", "user"
    confidence: float = Field(ge=0, le=1, default=1.0)
    sensitivity: Literal["public", "internal", "confidential"] = "internal"
    expires_at: datetime | None = None


class MemoryProvider(Protocol):
    async def retrieve(
        self, query: str, ctx: ExecutionContext, *, limit: int = 5
    ) -> list[MemoryRecord]: ...
    async def store(self, record: MemoryRecord, ctx: ExecutionContext) -> UUID: ...
    async def delete(self, memory_id: UUID, ctx: ExecutionContext) -> None: ...
```

### 5.5 Runtime

``` python
class AgentRuntime(Protocol):
    async def execute(self, ctx: ExecutionContext, task: "TaskInput") -> "RunResult": ...
    async def cancel(self, run_id: UUID, reason: str) -> None: ...
```

### 5.6 Erros padronizados

``` text
EngineError (code, safe_message, retryable)
├── ContextError                 # token inválido, versão não publicada
├── PolicyDenied                 # retryable = False
├── BudgetExceeded               # retryable = False
├── LimitExceeded                # iterações/tool calls/tokens
├── ToolError
│   ├── ToolNotFound
│   ├── ToolValidationError      # argumentos fora do schema
│   ├── ToolTimeout
│   └── ToolExecutionError
├── ProviderError
│   ├── ProviderUnavailable      # retryable = True (5xx, conexão)
│   ├── ProviderRateLimited      # retryable = True, respeita Retry-After
│   ├── ProviderAuthError        # retryable = False
│   ├── ProviderBadRequest       # retryable = False
│   └── ContextWindowExceeded    # retryable = True após reduzir o contexto
├── EmbeddingsUnavailable        # retryable = True (fatia 5)
├── Cancelled
└── TimedOut
```

Códigos acrescentados na fatia 5: `org_budget_exceeded` (subclasse de
`BudgetExceeded`), `tool_error_limit` (três erros de ferramenta seguidos),
`unsafe_resume` (seção 12.3) e `embeddings_unavailable`.

`safe_message` nunca contém segredos, prompts completos nem dados de outro
tenant. Ele pode ser exibido ao usuário.

------------------------------------------------------------------------

## 6. Máquina de estados

### 6.1 Run

``` text
                 +-----------+
     run.start   |  Queued   |
    ------------>+-----------+
                       | worker adquire lease
                       v
                 +-----------+  aguardando input  +-----------------+
           +---->|  Running  |------------------->| WaitingForInput |
           |     +-----------+<-------------------+-----------------+
           |       |  |  |  |       input recebido
           |       |  |  |  +--> Succeeded
           |       |  |  +-----> Failed
           |       |  +--------> Cancelled
           |       +-----------> TimedOut
           |       ação exige aprovação
           +-----> WaitingForApproval --(decidido ou vencido)--> Queued
```

| De | Para | Gatilho | Quem |
|---|---|---|---|
| — | Queued | `run.start` aceito | Engine (Go cria o registro) |
| Queued | Running | Lease adquirido | Worker |
| Queued | Cancelled | `run.cancel` antes de iniciar | Engine |
| Running | Succeeded | Resposta final do modelo | Worker |
| Running | Failed | Erro não recuperável ou retries esgotados | Worker |
| Running | Cancelled | `run.cancel` ou kill switch | Worker |
| Running | TimedOut | `deadline` atingido | Worker / dispatcher do Go |
| Running | WaitingForInput | Ferramenta `ask_user` [Posterior] | Worker |
| WaitingForInput | Running | Nova mensagem do usuário | Engine |
| WaitingForInput | Cancelled / TimedOut | Cancelamento / expiração | Engine |
| Running | WaitingForApproval | Ferramenta exige aprovação (seção 9.5) | Worker |
| WaitingForApproval | Queued | Aprovado, recusado ou vencido | Go (decisão ou `expire_approvals`) |
| WaitingForApproval | Cancelled | Parar a conversa ou cancelar a tarefa | Go |

Invariantes:

-   `Succeeded`, `Failed`, `Cancelled` e `TimedOut` são terminais: nenhuma
    transição sai deles.
-   Toda transição é gravada com `UPDATE ... WHERE status = :esperado`
    (compare-and-set). Se nenhuma linha for afetada, outra parte já mudou o
    estado, e o worker aborta sem efeito colateral.
-   Cada transição gera exatamente um evento `run.status_changed` com `seq`
    crescente.
-   Desde a fatia 6, `WaitingForApproval` é usado (seção 9.5): o Run fica
    sem dono enquanto espera, e o tempo parado não conta no prazo.
    `WaitingForInput` fica para depois: o Run termina ao responder e a
    próxima mensagem cria outro Run.

### 6.2 Step

Estados: `Pending`, `Running`, `Succeeded`, `Failed`, `Skipped`.

Tipos de Step: `model_call`, `tool_call`, e [Posterior] `delegation` e
`approval`. Um `tool_call` em `Running` sem conclusão após uma queda do
worker é tratado conforme a seção 12.3.

------------------------------------------------------------------------

## 7. Protocolo de execução

``` python
async def execute(ctx: ExecutionContext, task: TaskInput) -> RunResult:
    agent = await load_published_version(ctx.agent_version_id, ctx.security)
    state = await checkpoints.load_or_init(ctx.run_id)   # retomada, seção 12
    await transition(ctx.run_id, "Queued", "Running")

    while True:
        guard(ctx, state)        # cancelamento, kill switch, deadline, limites, orçamento

        messages = await context_builder.build(agent, state, ctx)
        tools = tool_runtime.allowed_tools(agent, ctx)
        model = router.select(agent, tools, messages, ctx)

        response = await call_model_streaming(model, messages, tools, ctx)  # Step model_call
        budget.record(response.usage, model)
        state.append(response.message)
        await checkpoints.save(state)

        if response.finish_reason != FinishReason.TOOL_CALLS:
            await finalize(ctx, state, response)                  # Succeeded
            return

        for call in response.message.tool_calls:                  # sequencial no MVP
            guard(ctx, state)
            result = await tool_runtime.run(call, agent, ctx)     # Step tool_call
            state.append(tool_message(result))
            await checkpoints.save(state)

        state.iterations += 1
```

`guard` lança `Cancelled`, `TimedOut`, `LimitExceeded` ou `BudgetExceeded`, e
o handler externo converte a exceção na transição correspondente.

Regras:

-   **Limites por Run** (vindos do comando, com padrão e teto por plano):
    `max_iterations` (padrão 10), `max_tool_calls` (20), `max_total_tokens`,
    `max_cost_usd`, `timeout_seconds` (300).
-   Se o modelo devolver `LENGTH`, o engine pede continuação uma vez; se
    estourar de novo, finaliza com a resposta parcial e um aviso.
-   Se o modelo pedir uma ferramenta inexistente ou não autorizada, o engine
    devolve um `ToolResult` de erro ao modelo (não interrompe o Run). Três
    erros seguidos de ferramenta encerram o Run com `Failed`.
-   Tool calls paralelos ficam para depois; no MVP, a execução é sequencial
    na ordem devolvida pelo modelo.
-   **Mensagens de ferramenta não vão para `messages` (decisão da fatia 5).**
    O vaivém assistente → ferramenta → assistente de um Run fica no
    checkpoint (`turns`) e em `tool_executions`; a conversa guarda só a
    resposta final, com os trechos de texto separados por linha em branco
    quando houve ferramenta no meio. Assim o histórico das próximas
    mensagens vale para qualquer provedor.
-   Um Run executa em exatamente um worker por vez (lease, seção 12.2).

------------------------------------------------------------------------

## 8. Provedores e Model Router

### 8.1 Adaptadores

| Adaptador | Cobre | Fase |
|---|---|---|
| `openai_compatible` | OpenAI, Groq, DeepSeek, xAI, vLLM, LM Studio, qualquer endpoint `/v1/chat/completions` | MVP |
| `ollama` | Ollama nativo (`/api/chat`) | MVP |
| `anthropic` | API Messages nativa | Posterior |
| `gemini` | API nativa | Posterior |

Responsabilidades de cada adaptador:

-   Converter `ChatRequest` para o formato do provedor e voltar, incluindo
    tool calls (montando os `arguments` incrementais do streaming até formar
    um JSON completo).
-   Normalizar `finish_reason` e `usage`. Se o provedor não informar o uso, o
    adaptador estima com tokenizer e marca `estimated: true`.
-   Mapear erros HTTP para a hierarquia da seção 5.6.
-   Declarar `ModelCapabilities` a partir do cadastro de modelos (MOD-03),
    com sobrescrita manual permitida.

### 8.2 Resiliência

-   Timeout de conexão (5 s) e timeout total por chamada (do `ChatRequest`).
-   Retry só para erros `retryable`: até 3 tentativas, backoff exponencial
    com jitter (base 1 s, teto 20 s), respeitando `Retry-After`.
-   **Não** há retry depois que o streaming começou a emitir texto ao cliente:
    nesse caso, o Step falha e o fallback não se aplica.
-   Circuit breaker por provedor (implementado na fatia 5, mais simples que
    a proporção por janela): 5 falhas `ProviderUnavailable` ou
    `ProviderRateLimited` (depois dos retries) em 60 s abrem o circuito por
    30 s; uma chamada bem-sucedida zera a contagem. Com o circuito aberto, a
    chamada falha na hora com `ProviderUnavailable`, o que aciona o modelo
    reserva. O estado fica no Redis (`cb:provider:{id}:fails` e `:open`),
    compartilhado entre workers.

### 8.3 Roteamento

-   **[MVP]** Fixo: usa `ProviderId`/`ModelId` da versão do agente. Se houver
    `fallback_model` configurado e o erro for `ProviderUnavailable`,
    `ProviderRateLimited` ou circuito aberto, tenta o fallback uma vez.
-   Com um modelo sem `supports_tools`, o agente roda sem ferramentas (elas
    não são oferecidas) em vez de falhar.
-   **[Posterior]** Roteamento por política: complexidade, custo, latência,
    tamanho de contexto e restrições de privacidade (ex.: "somente modelos
    locais").

------------------------------------------------------------------------

## 9. Tool calling e Tool Runtime

### 9.1 Registro e autorização

-   O Tool Registry mantém os `ToolDefinition` versionados de ferramentas
    internas e, depois, de MCP e conectores.
-   Uma ferramenta só aparece para o modelo se **todas** as condições valerem:
    1.  está habilitada na versão do agente (`AgentTools`);
    2.  os `required_scopes` estão contidos em `ctx.security.scopes`;
    3.  não está bloqueada por kill switch (`killswitch:tool:<nome>`);
    4.  o modelo declara `supports_tools`.

    Todos os riscos são oferecidos desde a fatia 6; quem decide se a chamada
    pede aprovação é o worker, pela tabela da seção 9.5.

    No MVP, o escopo exigido é `tool:<nome>`, emitido pelo Go para cada
    ferramenta da versão publicada.
-   A autorização é **reavaliada no momento da execução**, não só na hora de
    listar.

### 9.2 Pipeline de execução

``` text
ToolCallRequest
  -> resolve ferramenta (ToolNotFound)
  -> Policy Engine (PolicyDenied)
  -> valida argumentos com JSON Schema (ToolValidationError)
  -> rate limit por (org, ferramenta)
  -> resolve credenciais (injetadas no executor, nunca nos argumentos)
  -> executa com timeout
  -> trunca saída e aplica redaction
  -> grava tool_execution + evento tool.completed
  -> devolve ToolResult (trusted = False) ao loop
```

### 9.3 Ferramentas iniciais [MVP]

| Ferramenta | Risco | Idempotente | Descrição |
|---|---|---|---|
| `current_time` | read | Sim | Data e hora no fuso informado |
| `http_get` | read | Sim | GET em URL de domínio da lista `allowed_domains` do agente (config da ferramenta na versão publicada; `*.dominio.com` cobre subdomínios); sem IPs privados (proteção contra SSRF), limite de tamanho e de redirects, só `text/*` e JSON |
| `memory_search` | read | Sim | Busca nas memórias do usuário e do agente (seção 11) |
| `memory_save` | draft | Não* | Grava fato semântico com proveniência `tool:memory_save` |
| `kb_search` | read | Sim | Stub com a mesma interface do RAG futuro (MOD-10) |

\* `memory_save` deduplica pelo hash do conteúdo normalizado (espaços
colapsados, minúsculas) no escopo organização + dono + agente, com
`ON CONFLICT DO NOTHING`. Por isso é marcada como segura para reexecução
(`resume_safe`) na retomada.

Implementação (fatia 5): argumentos validados com JSON Schema (Draft
2020-12); timeout por ferramenta (`current_time` 5 s, `http_get` 20 s,
memórias 45 s), com o pedido de cancelamento verificado durante a espera;
saída truncada em `max_output_chars`; query string removida das URLs
gravadas. O `http_get` não tem nenhum host interno liberado, aceita só
`https` na porta 443 e refaz a checagem de domínio a cada redirect (até 3).
Erro de ferramenta volta ao modelo como `ToolResult(ok=False)`; três
seguidos encerram o Run com `tool_error_limit`; passar de `max_tool_calls`
encerra com `limit_exceeded`.

Ferramentas do workspace (fatia 6), executadas pelo `sandbox-runner`
(seção 9.6), sempre na pasta da organização e do agente da versão
publicada:

| Ferramenta | Risco | Idempotente | Descrição |
|---|---|---|---|
| `fs_list` | read | Sim | Lista arquivos e pastas (filtro glob, recursivo opcional) |
| `fs_read` | read | Sim | Lê arquivo de texto (até 100 mil caracteres; binário é recusado) |
| `fs_write` | write | Sim | Cria ou substitui; a versão anterior vai para `.nexora/history` |
| `fs_edit` | write | Não | Substitui um trecho que aparece exatamente uma vez |
| `fs_delete` | destructive | Não | Move para `.nexora/trash` |
| `shell_exec` | write | Não | `bash -c` num contêiner descartável, cwd `/workspace`; config do agente: `network`, `timeout_seconds` (até 600), `memory_mb` (128 a 4096) |

A pasta `.nexora` é reservada: as ferramentas do agente não escrevem
nela. O conteúdo de `fs_write` e `fs_edit` não vai para auditoria nem
eventos, só o tamanho; quem decide a aprovação vê o conteúdo (até 4000
caracteres por argumento).

### 9.5 Approval Center (fatia 6)

Política = risco da ferramenta x autonomia do agente:

| Risco \ Autonomia | assistant | assisted | controlled_autonomous | proactive |
|---|---|---|---|---|
| read, draft | auto | auto | auto | auto |
| write | aprovação | aprovação | auto | auto |
| destructive | aprovação | aprovação | aprovação | auto |
| external_irreversible | aprovação | aprovação | aprovação | aprovação |

Autonomia desconhecida conta como `assistant`.

Fluxo:

1.  Antes de abrir o Step da ferramenta, o worker procura a aprovação de
    `(run_id, tool_call_id)`.
2.  Sem aprovação: numa transação, grava `approvals` (prévia dos
    argumentos, `payload_hash` = sha256 de ferramenta, versão, argumentos
    canônicos, Run e `tool_call_id`, validade de 24 h) e passa o Run a
    `waiting_for_approval` por CAS no lease, soltando o lease e gravando
    `waiting_since`. Emite `approval.requested` e
    `run.status_changed(waiting_for_approval)` e para, sem encerrar o Run.
3.  O Go decide (`POST /approvals/{id}/approve|reject`): numa transação,
    grava a decisão, devolve o Run a `queued` com o `deadline` empurrado
    pelo tempo parado e audita; depois do commit, publica `run.start` e o
    evento `approval.decided`. Pedidos vencidos são marcados por
    `expire_approvals()` e o Run também volta à fila.
4.  O worker que pega o Run sempre carrega o checkpoint (mesmo vindo de
    `queued`) e rederiva a chamada pendente. Aprovado com o mesmo hash:
    executa uma vez. Recusado, cancelado ou com hash diferente:
    `ToolResult(ok=False, error_code="rejected")` com o motivo, para o
    modelo seguir sem a ação (não conta como falha seguida de ferramenta).
    Vencido: o Run termina em `failed` com `approval_expired`.

Parar a conversa ou cancelar a tarefa durante a espera cancela o Run e os
pedidos pendentes dele (`cancelled`).

### 9.6 Sandbox (fatia 6)

-   Serviço `sandbox-runner` (Go, só biblioteca padrão), o único com acesso
    ao socket do Docker. O engine e a API falam com ele por HTTP numa rede
    interna (`sandbox`, sem saída), com token próprio (`RUNNER_TOKEN`).
-   Workspace por agente em `WORKSPACES_ROOT/{org}/{agent}` (volume
    `nexora_workspaces`, ou uma pasta do host com `WORKSPACES_HOST_PATH`).
    As operações de arquivo usam `os.Root`: `..` e links para fora são
    recusados.
-   Cada `shell_exec` roda num contêiner descartável da imagem
    `nexora-sandbox` (Debian slim com bash, python, node, git, curl, jq):
    usuário 1000, rootfs só leitura, `cap-drop ALL`, `no-new-privileges`,
    `/tmp` em tmpfs, limites de PIDs, memória (sem swap), CPU e tempo, saída
    cortada em 64 KB por fluxo, só a pasta do agente montada e rede
    desligada por padrão. Usa `runsc` (gVisor) se estiver instalado; senão,
    `runc` endurecido.
-   Contêineres que sobrarem (queda do runner) são removidos a cada minuto.

### 9.4 Regras

-   A saída de ferramenta é sempre dado **não confiável** (seção 10.3).
-   Segredos nunca entram em argumentos, resultados, prompts, logs ou eventos.
-   Ferramentas que executam código rodam em sandbox (seção 9.6). Diretório
    separado não conta como isolamento.
-   **[Posterior]** Ferramentas MCP passam pelo mesmo pipeline: o servidor MCP
    é registrado como integração e cada ferramenta exposta recebe um
    `ToolDefinition` com risco atribuído pelo administrador. O padrão é
    `write`, até ser reclassificada.

------------------------------------------------------------------------

## 10. Context Builder

### 10.1 Ordem de montagem

1.  **Instruções de plataforma** (fixas, versionadas no engine): regras de
    segurança, tratamento de conteúdo não confiável, formato de resposta.
2.  **Instruções do agente:** `Instructions`, `Role`, `Personality`,
    `Objectives` da versão publicada.
3.  **Memórias recuperadas** (seção 11), delimitadas como não confiáveis.
4.  **Histórico da conversa:** mensagens mais recentes primeiro, até o
    orçamento.
5.  **Mensagem atual do usuário.**
6.  **Mensagens do Run em andamento** (respostas do assistente e resultados
    de ferramentas).

### 10.2 Orçamento de tokens

``` text
disponível = context_window - max_output_tokens - margem(5%)
```

Prioridade de corte (do primeiro a sair para o último):

1.  Memórias de menor relevância.
2.  Mensagens antigas do histórico (cortar pares inteiros, nunca separar uma
    tool call de seu resultado).
3.  Resultados longos de ferramentas de iterações anteriores, trocados por
    `"[resultado truncado: N caracteres]"`.

Nunca são cortadas: instruções de plataforma, instruções do agente, mensagem
atual e o último par tool call/resultado. Se isso sozinho não couber, o Run
falha com `ContextWindowExceeded`.

**[Posterior]** Resumo incremental do histórico antigo, gravado como memória
`conversation`.

### 10.3 Conteúdo não confiável e prompt injection

-   Mensagens com `trusted = False` (resultados de ferramentas, memórias,
    documentos, páginas) são envolvidas em delimitadores explícitos com ID
    aleatório por Run, por exemplo `<untrusted id="r8f2">...</untrusted>`.
    O ID impede que o próprio conteúdo feche o delimitador.
-   As instruções de plataforma dizem ao modelo que esse conteúdo é dado e
    não instrução.
-   A defesa principal **não depende do modelo**: mesmo que uma injeção
    funcione, a autorização das ferramentas (seção 9.1), o escopo do token e
    os limites seguem valendo. Conteúdo recuperado não altera permissões,
    políticas nem o ExecutionContext.

------------------------------------------------------------------------

## 11. Memória

### 11.1 MVP

| Tipo | Armazenamento | Uso |
|---|---|---|
| Conversation | Tabela de mensagens (Go) lida pelo engine | Histórico, seção 10 |
| Semantic | Tabela `memories` + pgvector | Fatos gravados por `memory_save` ou pelo usuário |

-   Escopo obrigatório: `organization_id`, `owner_user_id` e, opcionalmente,
    `agent_id`. A busca filtra **sempre** por `organization_id` e
    `owner_user_id` do token, antes da similaridade vetorial.
-   **Embeddings são da plataforma (decisão da fatia 5)**, não do provedor
    do usuário: Ollama `/api/embed` com `bge-m3` (1024 dimensões), por
    `EMBEDDINGS_URL` e `EMBEDDINGS_MODEL`, usados pelo engine (ferramentas) e
    pelo Go (tela de memórias). O host vem da configuração e é confiável;
    não passa pela regra de egress dos provedores. Sem o serviço, salvar e
    buscar falham com `embeddings_unavailable` (503 na API, erro da
    ferramenta no engine). A coluna guarda `embedding_model` para permitir
    reindexação. Uma troca de modelo exige reindexar.
-   Busca híbrida simples: similaridade de cosseno (pgvector HNSW) e filtro
    por `expires_at`. Limite padrão de 5 resultados, com score mínimo
    configurável.
-   Proveniência (`source`), `confidence`, `sensitivity` e `expires_at` são
    obrigatórios no registro.
-   Deduplicação: hash normalizado do conteúdo por escopo, igual no Go e no
    engine (SHA-256 do texto com espaços colapsados e em minúsculas).
-   A busca do agente vê as memórias do usuário sem agente e as do próprio
    agente; nunca as de outro agente.

### 11.2 Regras

-   Memória **não amplia privilégio**: nenhum conteúdo de memória concede
    escopo, habilita ferramenta ou altera política.
-   Memórias `confidential` só entram no contexto de agentes do mesmo dono,
    e nunca em eventos ou logs.
-   Exclusão (pelo usuário ou por LGPD) remove o registro e o vetor. Não há
    soft delete para conteúdo de memória.

### 11.3 Posterior

Episodic, Procedural, User, Shared, consolidação, detecção de conflito e
revisão humana de memórias.

------------------------------------------------------------------------

## 12. Checkpoints e recuperação

### 12.1 Checkpoint

-   Gravado em `checkpoints` após cada Step concluído, na mesma transação que
    atualiza `execution_steps`.
-   Conteúdo: mensagens do Run, contadores (iterações, tool calls, tokens,
    custo), cursor do próximo Step, versão do schema do checkpoint.
-   Na fatia 5, o checkpoint guarda em `turns` as mensagens do Run além do
    histórico (assistente com `tool_calls`, resultados `tool`), mais
    `iterations`, `tool_calls`, `tool_errors` e o texto já entregue. Na
    retomada, as chamadas pedidas pelo modelo e ainda sem resultado são
    reexecutadas se a ferramenta for `resume_safe`; um Step `tool_call`
    aberto de ferramenta que não é segura (ou desconhecida) leva a
    `unsafe_resume`.
-   Só o último checkpoint é necessário para retomar. Os anteriores são
    mantidos por N dias para auditoria e depois expurgados.

### 12.2 Lease

-   O worker adquire o Run com
    `UPDATE task_executions SET lease_owner = :w, lease_until = now() + 30s WHERE id = :id AND (lease_until IS NULL OR lease_until < now())`.
-   Heartbeat a cada 10 s renova `lease_until`. Se a renovação falhar, o
    worker abandona o Run sem gravar nada (outro worker pode ter assumido).
-   **Quem reagenda é o Go (decisão da fatia 4).** Com RLS, nenhum serviço
    varre execuções de todas as organizações; a função `SECURITY DEFINER`
    `runs_needing_dispatch(limit)` (só `EXECUTE` para `nexora_api`) devolve
    apenas IDs, tenant e a ação. Um dispatcher no processo da API (a cada
    5 s, com `pg_try_advisory_lock` para rodar em uma instância só):
    -   republica `run.start`, com context token novo, para Runs `queued`
        não publicados há 15 s (cobre a falha de publicar logo depois do
        commit) e para Runs `running` com lease vencido;
    -   marca `timed_out` os que passaram do `deadline`;
    -   marca `failed` com `resume_limit` os que já foram retomados 2 vezes
        e com `dispatch_failed` os `queued` publicados 5 vezes sem início.

    Ao encerrar um Run, o Go grava a flag `cancel:{run_id}` (para o engine
    parar, se ainda estiver rodando) e avisa o navegador pelo stream. O
    engine não tem reaper próprio.

### 12.3 Regras de retomada

| Situação na queda | Ação |
|---|---|
| Último Step concluído e checkpoint salvo | Retoma do próximo Step |
| `model_call` em andamento | Refaz a chamada (sem efeito externo). Os deltas já enviados são descartados pelo cliente via `seq`/`step_id` |
| `tool_call` em andamento, ferramenta `idempotent = true` | Reexecuta |
| `tool_call` em andamento, ferramenta não idempotente | **Não** reexecuta: o Step vai para `Failed`, o Run vai para `Failed` com `error_code = "unsafe_resume"` |

Retomadas por Run são limitadas (padrão: 2). Acima disso, o Run vai para
`Failed`.

### 12.4 Idempotência de comandos

-   `idempotency_key` é única por organização (`UNIQUE (organization_id, idempotency_key)`).
    Um comando repetido devolve o Run existente, sem criar outro.
-   `command_id` processado fica registrado. Reentregas do RabbitMQ são
    ignoradas.

------------------------------------------------------------------------

## 13. Orçamento, cancelamento e timeout

### 13.1 Budget Meter

-   **Antes** de cada `model_call`: estima o custo máximo
    (`input_tokens` do contexto montado + `max_output_tokens`, multiplicados
    pelo preço do modelo) e verifica se cabe em `max_cost_usd - consumido` e
    no limite mensal da organização.
-   **Limite mensal da organização (fatia 5):** `organizations.monthly_budget_usd`
    (vazio = sem limite), alterável só pelo dono. O gasto do mês (UTC) vem
    de `org_month_spend()`, função `SECURITY DEFINER` que soma o
    `usage_records` da organização inteira (o RLS só mostraria o do
    usuário). O engine **reserva** o custo estimado num ZSET do Redis
    (`budget:{org}:{AAAAMM}:reserved`, um membro por reserva com expiração)
    por um script Lua atômico, que recusa se `gasto + reservas + estimativa`
    passar do limite. **Após** a chamada, a reserva é devolvida; o valor real
    já está em `usage_records`.
-   Se não couber no limite do Run: `budget_exceeded`. Se não couber no
    limite da organização: `org_budget_exceeded`. Nos dois casos o Run vai
    para `Failed`.
-   Todo consumo gera `usage_records` (tokens, custo, modelo, provedor, flag
    `estimated`). O Go consolida em `CostRecords` e corrige com lançamentos
    compensatórios, nunca com edição.
-   Modelos locais (Ollama, vLLM próprio) têm preço 0 por padrão, mas
    continuam contabilizando tokens.

### 13.2 Cancelamento

-   `POST /conversations/{id}/stop` no Go: Run ainda `queued` é cancelado
    direto pelo Go (CAS de status); Run `running` recebe a flag
    `cancel:{run_id}` no Redis e quem faz a transição é o engine. Não há
    comando `run.cancel`: a flag basta.
-   O worker verifica a flag em `guard()` entre Steps e, durante o streaming,
    a cada chunk. Ao detectar: fecha o stream do provedor, aborta a ferramenta
    em execução (cancelamento cooperativo via `asyncio`), salva o checkpoint e
    faz a transição para `Cancelled`.
-   Uma ferramenta que não termina no período de graça (5 s) é abandonada.
    O resultado tardio é descartado.

### 13.3 Timeout

-   `deadline = início + timeout_seconds`, verificado em `guard()`. Cada
    chamada de modelo ou ferramenta usa `min(timeout próprio, tempo restante)`.
-   O dispatcher do Go (seção 12.2) cobre Runs cujo worker morreu e Runs que
    passaram do prazo. O Go define `deadline = criação + timeout_seconds +
    30 s` (folga de fila).

### 13.4 Kill switch

Flags no Redis, lidas em `guard()` e no Command Consumer:

| Chave | Efeito |
|---|---|
| `killswitch:org:{id}` | Recusa novos Runs e cancela os ativos da organização |
| `killswitch:agent:{id}` | Idem para o agente |
| `killswitch:tool:{name}` | Remove a ferramenta das listas e bloqueia sua execução |
| `killswitch:provider:{id}` | Trata o provedor como indisponível (usa fallback, se houver) |

Revogar credenciais e cancelar rotinas fica com o Go e o vault.

------------------------------------------------------------------------

## 14. Políticas de segurança

-   **Policy Engine**, interface única:
    `decide(action, resource, ctx) -> Allow | Deny(reason)`. No MVP, as regras
    são estáticas em código: escopos do token, risco da ferramenta,
    allowlist de domínios e kill switches. **[Posterior]** Regras declarativas
    por organização (ex.: OPA/Cedar, a avaliar) e o resultado
    `RequireApproval`.
-   **Tenant:** todo acesso ao banco passa por um repositório que exige
    `SecurityContext` e aplica `organization_id`/`owner_user_id`. A sessão do
    Postgres define `SET LOCAL app.organization_id` e `app.user_id` para as
    políticas de RLS, como segunda camada.
-   **Credenciais:** o Credential Resolver busca o segredo no vault pelo
    `credential_ref`, mantém o valor só em memória pelo tempo da chamada e
    registra o acesso para auditoria. Segredos nunca são serializados em
    checkpoints.
    -   **Formato no MVP** (tabela `credentials`, escrito pelo Go em
        `internal/platform/secrets`): AES-256-GCM; a chave de 32 bytes vem
        do ambiente (`CREDENTIALS_KEY`), identificada por `key_id`, e as
        chaves antigas (`CREDENTIALS_OLD_KEYS`) continuam decifrando. Cada
        registro tem `nonce` de 12 bytes aleatórios e `ciphertext` com a tag
        de 16 bytes no fim. O AAD é `organization_id || credential_id` (os
        16 bytes de cada UUID), o que impede usar o texto cifrado em outra
        organização ou em outro registro. Só credenciais com
        `revoked_at IS NULL` são válidas.
    -   Cada decifragem gera o evento de auditoria `credential.decrypt`, com
        o motivo (ex.: `provider_test`, `run`) e sem o valor.
-   **Redaction:** um filtro aplicado a logs, eventos e `tool_executions`
    remove valores de credenciais conhecidas do Run e padrões comuns (chaves
    de API, tokens Bearer, JWT).
-   **Rede:** o engine só sai para provedores cadastrados e para a allowlist
    de `http_get`. Egress de ferramentas passa por proxy com bloqueio de
    faixas privadas e de metadata de nuvem.
    -   **Regra de egress** (a mesma do Go, `internal/platform/egress`): o IP
        é checado no momento da conexão, depois da resolução de DNS, o que
        cobre nomes que resolvem para endereços internos e DNS rebinding.
        Ficam bloqueados loopback, redes privadas, link-local (inclui
        169.254.169.254), CGNAT, IPv6 ULA, multicast, endereços não
        especificados, reservados e de documentação, NAT64, 6to4 e Teredo.
        A exceção são os `host:porta` de `PROVIDER_ALLOWED_HOSTS`, liberados
        pelo administrador (ex.: `ollama:11434`). Fora dessa lista, só
        `https`. Redirects não são seguidos, proxies do ambiente são
        ignorados e o tamanho da resposta é limitado.
-   **Auditoria:** transições de Run, tool calls, decisões `Deny` e acessos a
    credenciais geram registros consumidos pelo Go em `AuditLogs`.

------------------------------------------------------------------------

## 15. Persistência

PostgreSQL compartilhado com o backend Go, com propriedade de escrita
definida por tabela. Toda tabela tem `organization_id`, `owner_user_id`,
`created_at` e RLS habilitado.

| Tabela | Escrita por | Colunas principais |
|---|---|---|
| `task_executions` | Go cria (Queued); Engine atualiza | `id`, `task_id`, `agent_version_id`, `status`, `idempotency_key`, `limits` (jsonb), `lease_owner`, `lease_until`, `deadline`, `resume_count`, `error_code`, `started_at`, `finished_at`, `correlation_id` |
| `execution_steps` | Engine | `id`, `run_id`, `seq`, `type`, `status`, `model`, `tool_name`, `started_at`, `finished_at`, `error_code` |
| `tool_executions` | Engine | `id`, `step_id`, `run_id`, `tool_name`, `tool_version`, `arguments_redacted` (jsonb), `result_summary`, `ok`, `duration_ms` |
| `checkpoints` | Engine | `run_id`, `step_seq`, `schema_version`, `state` (jsonb), `created_at` |
| `usage_records` | Engine | `id`, `run_id`, `step_id`, `provider_id`, `model`, `input_tokens`, `output_tokens`, `cost_usd`, `estimated` |
| `memories` | Engine (via API do Go ou ferramenta) | `id`, `agent_id`, `type`, `content`, `content_hash`, `embedding` (vector), `embedding_model`, `source`, `confidence`, `sensitivity`, `expires_at` |
| `engine_processed_commands` | Engine | `command_id`, `processed_at` |

As migrações ficam em um único lugar (`ai-platform-api/migrations/`), com o
Go como dono do schema. O engine não executa DDL.

------------------------------------------------------------------------

## 16. Observabilidade

-   **Traces (OpenTelemetry):** o `traceparent` do comando continua o trace
    do Go. Spans: `run` → `step.model_call` / `step.tool_call` →
    `llm.request`, `tool.execute`, `memory.retrieve`, `db.*`.
-   **Atributos padronizados:** `nexora.organization_id`, `nexora.run_id`,
    `nexora.agent_id`, `nexora.agent_version_id`, `gen_ai.system`,
    `gen_ai.request.model`, `gen_ai.usage.input_tokens`,
    `gen_ai.usage.output_tokens`, `nexora.tool.name`, `nexora.cost_usd`
    (seguindo as convenções semânticas `gen_ai.*` do OpenTelemetry, conferindo
    a versão estável vigente na implementação).
-   **Métricas:** runs por status, duração de run (histograma), latência até o
    primeiro token, latência por provedor/modelo, erros por código, retries,
    estado do circuit breaker, tool calls por ferramenta/resultado, tokens e
    custo, profundidade da fila e leases vencidos.
-   **Logs:** JSON estruturado com `trace_id`, `run_id` e `organization_id`.
    Prompts e respostas completos **não** vão para log por padrão; o modo
    debug é por organização, com tempo limitado e redaction.

------------------------------------------------------------------------

## 17. API interna do engine

HTTP interno (FastAPI), acessível só pela rede privada, com autenticação
de serviço (mTLS ou token de workload, seção 6.5 do documento-base).

| Método | Endpoint | Descrição |
|---|---|---|
| GET | `/health` | Liveness |
| GET | `/ready` | Readiness (Postgres, Redis, RabbitMQ) |
| GET | `/v1/runs/{id}` | Estado, Steps e consumo de um Run (exige context token) |
| POST | `/v1/providers/test` | Testa conectividade e capacidades de um provedor ou modelo |
| GET | `/v1/tools` | Catálogo de ferramentas internas e seus schemas |

O ciclo de vida dos Runs é tratado só via mensageria. O OpenAPI do engine
é gerado pelo FastAPI e versionado em `ai-agent-engine/`.

------------------------------------------------------------------------

## 18. Testes e avaliação

| Tipo | Escopo | Fase |
|---|---|---|
| Unitários | Contratos, Context Builder (orçamento e cortes), Budget Meter, Policy Engine, redaction | MVP |
| Máquina de estados | Todas as transições válidas; toda transição inválida é rejeitada; CAS concorrente | MVP |
| Contrato de provedores | Servidor fake OpenAI-compatible e Ollama: tool calls, streaming fragmentado, erros 429/5xx, `usage` ausente | MVP |
| Integração | Engine + Postgres + Redis + RabbitMQ (Testcontainers): jornada completa do MVP | MVP |
| Acesso cruzado | Run da org A não lê memória, mensagens, checkpoints nem credenciais da org B, nem de outro usuário da mesma org; RLS ativo | MVP |
| Segurança | Prompt injection em resultado de ferramenta não consegue chamar ferramenta não autorizada; SSRF em `http_get`; segredo não aparece em logs/eventos | MVP |
| Resiliência | Matar o worker no meio de `model_call` e de `tool_call` (idempotente e não idempotente); provedor fora; cancelamento durante streaming | MVP |
| Carga | Runs concorrentes por worker; latência até o primeiro token | Antes do lançamento |
| Avaliação de agentes | Datasets versionados, critérios automáticos e LLM-as-judge, comparação entre versões | Posterior |

Critério de pronto do MVP para o engine: a jornada da seção 10.1 do
documento-base (criar agente → selecionar modelo → conversar → executar
ferramenta autorizada → acompanhar → consultar histórico) passa no teste de
integração com OpenAI-compatible (fake) e com Ollama real.

------------------------------------------------------------------------

## 19. Decisões em aberto

| # | Decisão | Recomendação inicial |
|---|---|---|
| 1 | Usar LangGraph no MVP? | Não. O loop da seção 7 é simples; avaliar na Fase 3 (multiagente) atrás da interface `AgentRuntime`. |
| 2 | Streaming via Redis Streams + Go, ou WebSocket direto do engine? | Redis Streams: mantém o Go como único ponto público e de autenticação. |
| 3 | Tecnologia de sandbox | Decidido na fatia 6: contêiner Docker endurecido por comando, com gVisor (`runsc`) quando instalado (seção 9.6). Firecracker ou Kata continuam opções para multi-tenant hospedado. |
| 4 | Custo de modelos locais | Preço 0 com tokens contabilizados; custo de infraestrutura fica para FinOps. |
| 5 | Modelo de embeddings padrão | `bge-m3` no Ollama (decidido na fatia 5); benchmark em português com o modelo real ainda pendente. |
| 6 | Motor de políticas declarativas | OPA ou Cedar, a decidir junto com o Approval Center. |
| 7 | Contagem de tokens antes da chamada | Tokenizer por família de modelo; fallback por heurística (caracteres/4) marcado como estimado. |

Versões de linguagens e bibliotecas (Python, FastAPI, Pydantic, cliente
RabbitMQ, OpenTelemetry) devem ser verificadas nas fontes oficiais no início
da implementação e registradas no `pyproject.toml`, conforme a regra da
seção 6 do documento-base.
