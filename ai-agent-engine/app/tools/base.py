"""Tipos comuns das ferramentas internas (spec, seção 9)."""

from collections.abc import Callable, Coroutine
from dataclasses import dataclass, field
from typing import Any
from urllib.parse import urlsplit, urlunsplit
from uuid import UUID

from app.contracts import SecurityContext, ToolDefinition

# Tamanho dos textos guardados em tool_executions e enviados nos eventos.
SUMMARY_CHARS = 200
REDACTED_STRING_CHARS = 200


@dataclass(frozen=True, slots=True)
class ToolContext:
    """O que a ferramenta sabe da execução. O tenant vem só do context token."""

    sec: SecurityContext
    run_id: UUID
    agent_id: UUID
    conversation_id: UUID | None
    task_id: UUID | None
    config: dict[str, Any] = field(default_factory=dict)  # config da versão publicada


@dataclass(frozen=True, slots=True)
class ToolOutput:
    content: str  # vai para o modelo, como conteúdo não confiável
    summary: str  # vai para tool_executions e para os eventos (sem dados sensíveis)


type Executor = Callable[[dict[str, Any], ToolContext], Coroutine[Any, Any, ToolOutput]]


@dataclass(frozen=True, slots=True)
class Tool:
    definition: ToolDefinition
    run: Executor
    # Pode ser executada de novo numa retomada sem efeito duplicado. Vale
    # para as idempotentes e para as que deduplicam a gravação (memory_save).
    resume_safe: bool
    redact: Callable[[dict[str, Any]], dict[str, Any]] | None = None


def redact_arguments(args: dict[str, Any]) -> dict[str, Any]:
    """Argumentos para auditoria e eventos: textos longos cortados."""
    out: dict[str, Any] = {}
    for key, value in list(args.items())[:20]:
        if isinstance(value, str):
            out[key] = _cut(value, REDACTED_STRING_CHARS)
        elif isinstance(value, bool | int | float) or value is None:
            out[key] = value
        else:
            out[key] = "[omitido]"
    return out


def redact_url(url: str) -> str:
    """Sem usuário, senha, query string nem fragmento, que podem levar tokens."""
    try:
        parts = urlsplit(url)
    except ValueError:
        return "[url inválida]"
    host = parts.hostname or ""
    netloc = f"{host}:{parts.port}" if parts.port else host
    return _cut(urlunsplit((parts.scheme, netloc, parts.path, "", "")), REDACTED_STRING_CHARS)


def _cut(text: str, limit: int) -> str:
    return text if len(text) <= limit else text[: limit - 1] + "…"


def summarize(text: str) -> str:
    return _cut(" ".join(text.split()), SUMMARY_CHARS)
