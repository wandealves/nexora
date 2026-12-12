"""Contratos de domínio do Agent Engine (spec, seção 5).

Só tipos e interfaces, sem implementação. Provedores, ferramentas, memória e
runtime dependem destes contratos, nunca de um SDK ou framework específico.
"""

from collections.abc import AsyncIterator
from datetime import datetime
from decimal import Decimal
from enum import StrEnum
from typing import Any, Literal, Protocol
from uuid import UUID

from pydantic import BaseModel, ConfigDict, Field

# --------------------------------------------------------------- contexto


class SecurityContext(BaseModel):
    """Identidade com que o run executa. Vem só do context token assinado pelo Go."""

    model_config = ConfigDict(frozen=True)

    organization_id: UUID
    owner_user_id: UUID
    scopes: frozenset[str]
    token_id: str


class Limits(BaseModel):
    model_config = ConfigDict(frozen=True)

    max_iterations: int = Field(default=10, ge=1)
    max_tool_calls: int = Field(default=20, ge=0)
    max_total_tokens: int = Field(default=200_000, ge=1)
    max_cost_usd: Decimal = Field(default=Decimal("0.50"), ge=0)
    timeout_seconds: int = Field(default=300, ge=1)


class ExecutionContext(BaseModel):
    model_config = ConfigDict(frozen=True)

    run_id: UUID
    agent_id: UUID
    agent_version_id: UUID
    conversation_id: UUID | None
    security: SecurityContext
    limits: Limits
    deadline: datetime
    correlation_id: str
    traceparent: str | None = None


# ----------------------------------------------------------------- estados


class RunStatus(StrEnum):
    QUEUED = "queued"
    RUNNING = "running"
    WAITING_FOR_APPROVAL = "waiting_for_approval"  # reservado; não ocorre no MVP
    WAITING_FOR_INPUT = "waiting_for_input"  # reservado; não ocorre no MVP
    SUCCEEDED = "succeeded"
    FAILED = "failed"
    CANCELLED = "cancelled"
    TIMED_OUT = "timed_out"


TERMINAL_RUN_STATUSES = frozenset(
    {RunStatus.SUCCEEDED, RunStatus.FAILED, RunStatus.CANCELLED, RunStatus.TIMED_OUT}
)


class StepStatus(StrEnum):
    PENDING = "pending"
    RUNNING = "running"
    SUCCEEDED = "succeeded"
    FAILED = "failed"
    SKIPPED = "skipped"


# ------------------------------------------------------------------ modelos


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
    name: str | None = None  # nome da ferramenta, nas mensagens de papel tool
    trusted: bool = True  # False para conteúdo externo (spec, seção 10.3)


class ModelCapabilities(BaseModel):
    context_window: int
    max_output_tokens: int
    supports_tools: bool
    supports_streaming: bool
    supports_parallel_tool_calls: bool = False
    supports_json_mode: bool = False
    supports_vision: bool = False


class GenerationParams(BaseModel):
    temperature: float | None = None
    top_p: float | None = None
    max_output_tokens: int | None = None
    stop: list[str] = []


class FinishReason(StrEnum):
    STOP = "stop"
    TOOL_CALLS = "tool_calls"
    LENGTH = "length"
    CONTENT_FILTER = "content_filter"


class Usage(BaseModel):
    input_tokens: int
    output_tokens: int
    cached_input_tokens: int = 0
    estimated: bool = False


# ------------------------------------------------------------- ferramentas


class RiskLevel(StrEnum):
    READ = "read"
    DRAFT = "draft"
    WRITE = "write"
    DESTRUCTIVE = "destructive"
    EXTERNAL_IRREVERSIBLE = "external_irreversible"


class ToolDefinition(BaseModel):
    name: str = Field(pattern=r"^[a-z][a-z0-9_]{1,63}$")
    version: str
    description: str
    input_schema: dict[str, Any]  # JSON Schema (draft 2020-12)
    risk: RiskLevel
    idempotent: bool
    timeout_seconds: float = 30
    max_output_chars: int = 20_000
    required_scopes: frozenset[str] = frozenset()


class ToolResult(BaseModel):
    tool_call_id: str
    ok: bool
    content: str  # sempre tratado como não confiável
    truncated: bool = False
    error_code: str | None = None
    metadata: dict[str, Any] = {}


class ChatRequest(BaseModel):
    model: str
    messages: list[ChatMessage]
    tools: list[ToolDefinition] = []
    params: GenerationParams = GenerationParams()
    timeout_seconds: float


class ChatResponse(BaseModel):
    message: ChatMessage
    finish_reason: FinishReason
    usage: Usage
    provider_request_id: str | None = None


class StreamChunk(BaseModel):
    delta_text: str | None = None
    tool_call_delta: dict[str, Any] | None = None
    # Chamadas completas, montadas pelo adaptador a partir dos fragmentos;
    # vêm num chunk próprio, depois do texto.
    tool_calls: list[ToolCallRequest] | None = None
    finish_reason: FinishReason | None = None
    usage: Usage | None = None  # normalmente só no último chunk


class ModelProvider(Protocol):
    provider_type: str

    async def capabilities(self, model: str) -> ModelCapabilities: ...
    async def generate(self, request: ChatRequest) -> ChatResponse: ...
    def stream(self, request: ChatRequest) -> AsyncIterator[StreamChunk]: ...
    async def health_check(self) -> bool: ...


class ToolExecutor(Protocol):
    definition: ToolDefinition

    async def execute(self, arguments: dict[str, Any], ctx: ExecutionContext) -> ToolResult: ...


# ------------------------------------------------------------------ memória


class MemoryType(StrEnum):
    CONVERSATION = "conversation"
    SEMANTIC = "semantic"


class MemoryRecord(BaseModel):
    id: UUID | None = None
    type: MemoryType
    content: str
    agent_id: UUID | None  # None = memória do usuário, visível aos agentes dele
    source: str  # "conversation:<id>", "tool:<nome>", "user"
    confidence: float = Field(default=1.0, ge=0, le=1)
    sensitivity: Literal["public", "internal", "confidential"] = "internal"
    expires_at: datetime | None = None


class MemoryProvider(Protocol):
    async def retrieve(
        self, query: str, ctx: ExecutionContext, *, limit: int = 5
    ) -> list[MemoryRecord]: ...
    async def store(self, record: MemoryRecord, ctx: ExecutionContext) -> UUID: ...
    async def delete(self, memory_id: UUID, ctx: ExecutionContext) -> None: ...


# ------------------------------------------------------------------ runtime


class TaskInput(BaseModel):
    kind: Literal["conversation_message", "task"]
    conversation_id: UUID | None = None
    input_message_id: UUID | None = None
    task_id: UUID | None = None


class RunResult(BaseModel):
    run_id: UUID
    status: RunStatus
    output: str | None = None
    usage: Usage
    cost_usd: Decimal = Decimal(0)
    error_code: str | None = None


class AgentRuntime(Protocol):
    async def execute(self, ctx: ExecutionContext, task: TaskInput) -> RunResult: ...
    async def cancel(self, run_id: UUID, reason: str) -> None: ...


# -------------------------------------------------------------------- erros


class EngineError(Exception):
    """Base dos erros do engine. `safe_message` pode ser exibida ao usuário."""

    code = "engine_error"
    retryable = False

    def __init__(self, safe_message: str = "") -> None:
        super().__init__(safe_message or self.code)
        self.safe_message = safe_message


class ContextError(EngineError):
    code = "invalid_context"


class PolicyDenied(EngineError):
    code = "policy_denied"


class BudgetExceeded(EngineError):
    code = "budget_exceeded"


class OrgBudgetExceeded(BudgetExceeded):
    """Limite mensal de gasto da organização (não o limite do agente)."""

    code = "org_budget_exceeded"


class LimitExceeded(EngineError):
    code = "limit_exceeded"


class ToolError(EngineError):
    code = "tool_error"


class ToolNotFound(ToolError):
    code = "tool_not_found"


class ToolValidationError(ToolError):
    code = "tool_invalid_arguments"


class ToolTimeout(ToolError):
    code = "tool_timeout"


class ToolExecutionError(ToolError):
    code = "tool_execution_failed"


class ToolErrorLimit(EngineError):
    """Três erros de ferramenta seguidos encerram o Run (spec, seção 7)."""

    code = "tool_error_limit"


class ApprovalExpired(EngineError):
    """O pedido de aprovação venceu sem decisão."""

    code = "approval_expired"


class UnsafeResume(EngineError):
    """Retomada no meio de uma ferramenta que não pode ser repetida (spec, 12.3)."""

    code = "unsafe_resume"


class EmbeddingsUnavailable(EngineError):
    code = "embeddings_unavailable"
    retryable = True


class ProviderError(EngineError):
    code = "provider_error"


class ProviderUnavailable(ProviderError):
    code = "provider_unavailable"
    retryable = True


class ProviderRateLimited(ProviderError):
    code = "provider_rate_limited"
    retryable = True

    def __init__(self, safe_message: str = "", retry_after_seconds: float | None = None) -> None:
        super().__init__(safe_message)
        self.retry_after_seconds = retry_after_seconds


class ProviderAuthError(ProviderError):
    code = "provider_auth_failed"


class ProviderBadRequest(ProviderError):
    code = "provider_bad_request"


class ContextWindowExceeded(ProviderError):
    code = "context_window_exceeded"
    retryable = True  # após reduzir o contexto


class Cancelled(EngineError):
    code = "cancelled"


class TimedOut(EngineError):
    code = "timed_out"
