"""Contrato comum dos adaptadores, mapeamento de erros e retry (spec, 8.1 e 8.2)."""

import asyncio
import json
import random
from collections.abc import AsyncIterator, Awaitable, Callable
from dataclasses import dataclass
from datetime import UTC, datetime
from email.utils import parsedate_to_datetime
from typing import Any, Literal, Protocol

import httpx

from app.contracts import (
    ChatRequest,
    ContextWindowExceeded,
    EngineError,
    ProviderAuthError,
    ProviderBadRequest,
    ProviderError,
    ProviderRateLimited,
    ProviderUnavailable,
    StreamChunk,
    ToolDefinition,
)

MAX_RESPONSE_BYTES = 8 * 1024 * 1024
MAX_ERROR_BODY = 16 * 1024

type ProviderType = Literal["openai_compatible", "ollama"]


@dataclass(frozen=True, slots=True)
class ProviderConfig:
    type: ProviderType
    base_url: str
    api_key: str | None
    timeout_seconds: float


class StreamingProvider(Protocol):
    def stream(self, request: ChatRequest) -> AsyncIterator[StreamChunk]: ...


def make_provider(config: ProviderConfig, client: httpx.AsyncClient) -> StreamingProvider:
    # Importações locais evitam ciclo (os adaptadores usam este módulo).
    if config.type == "openai_compatible":
        from app.providers.openai_compatible import OpenAICompatible

        return OpenAICompatible(config, client)
    from app.providers.ollama import Ollama

    return Ollama(config, client)


class ResponseTooLarge(ProviderError):
    code = "provider_response_too_large"


class ByteBudget:
    """Limita o tamanho total de uma resposta em streaming."""

    def __init__(self, limit: int | None = None) -> None:
        self._left = MAX_RESPONSE_BYTES if limit is None else limit

    def take(self, line: str) -> None:
        self._left -= len(line) + 1
        if self._left < 0:
            raise ResponseTooLarge("resposta do provedor grande demais")


async def raise_for_status(resp: httpx.Response) -> None:
    if resp.status_code < 400:
        return
    body = b""
    async for chunk in resp.aiter_bytes():
        body += chunk
        if len(body) >= MAX_ERROR_BODY:
            break
    text = body[:MAX_ERROR_BODY].decode(errors="replace").lower()
    status = resp.status_code
    if status in (401, 403):
        raise ProviderAuthError("o provedor recusou a credencial")
    if status == 429:
        raise ProviderRateLimited(
            "o provedor limitou as requisições", retry_after_seconds=_retry_after(resp)
        )
    if status in (408, 409) or status >= 500:
        raise ProviderUnavailable(f"o provedor respondeu {status}")
    if "context_length" in text or "maximum context length" in text or "context window" in text:
        raise ContextWindowExceeded("a conversa excede a janela de contexto do modelo")
    raise ProviderBadRequest(f"o provedor recusou a requisição ({status})")


def _retry_after(resp: httpx.Response) -> float | None:
    raw = resp.headers.get("retry-after")
    if not raw:
        return None
    try:
        return max(0.0, float(raw))
    except ValueError:
        pass
    try:
        when = parsedate_to_datetime(raw)
    except TypeError, ValueError:
        return None
    return max(0.0, (when - datetime.now(UTC)).total_seconds())


def tool_schema(tool: ToolDefinition) -> dict[str, Any]:
    """Definição de ferramenta no formato "function" (OpenAI e Ollama)."""
    return {"name": tool.name, "description": tool.description, "parameters": tool.input_schema}


# Argumentos que não são um objeto JSON viram este campo: a validação do
# schema (additionalProperties: false) recusa e o modelo recebe o erro.
INVALID_ARGUMENTS_KEY = "__invalid_arguments__"


def parse_arguments(raw: Any) -> dict[str, Any]:
    if isinstance(raw, dict):
        return raw
    if isinstance(raw, str):
        if not raw.strip():
            return {}
        try:
            value = json.loads(raw)
        except json.JSONDecodeError:
            return {INVALID_ARGUMENTS_KEY: raw[:200]}
        if isinstance(value, dict):
            return value
    return {INVALID_ARGUMENTS_KEY: str(raw)[:200]}


def network_error(exc: httpx.HTTPError) -> ProviderUnavailable:
    if isinstance(exc, httpx.TimeoutException):
        return ProviderUnavailable("o provedor não respondeu a tempo")
    return ProviderUnavailable("falha de rede ao chamar o provedor")


type Sleep = Callable[[float], Awaitable[None]]


async def stream_with_retry(
    provider: StreamingProvider,
    request: ChatRequest,
    *,
    max_attempts: int = 3,
    base_delay: float = 1.0,
    max_delay: float = 20.0,
    sleep: Sleep = asyncio.sleep,
    rng: random.Random | None = None,
) -> AsyncIterator[StreamChunk]:
    """Repete erros retryable só enquanto nada foi emitido (spec, 8.2)."""
    rng = rng or random.Random()  # noqa: S311 (jitter, não criptografia)
    attempt = 0
    while True:
        attempt += 1
        emitted = False
        try:
            async for chunk in provider.stream(request):
                emitted = True
                yield chunk
            return
        except EngineError as exc:
            if emitted or not exc.retryable or attempt >= max_attempts:
                raise
            if isinstance(exc, ContextWindowExceeded):
                raise
            delay = min(max_delay, base_delay * 2 ** (attempt - 1)) * rng.uniform(0.5, 1.0)
            if isinstance(exc, ProviderRateLimited) and exc.retry_after_seconds is not None:
                delay = min(max_delay, exc.retry_after_seconds)
            await sleep(delay)
