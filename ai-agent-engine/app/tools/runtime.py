"""Autorização e execução de ferramentas (spec, 9.1 e 9.2).

Uma ferramenta aparece para o modelo só se estiver habilitada na versão
publicada, existir no registro, tiver risco permitido no MVP, o context
token trouxer o escopo `tool:<nome>`, não houver kill switch e o modelo
suportar ferramentas. Na hora de executar, tudo é conferido de novo: o
modelo pode pedir uma ferramenta que nunca foi oferecida.

Erros da ferramenta viram um ToolResult com ok = False para o modelo; o Run
segue (a contagem de erros seguidos fica com o worker).
"""

import asyncio
import logging
import time
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from typing import Any

from jsonschema import Draft202012Validator
from redis.asyncio import Redis

from app.contracts import (
    MVP_ALLOWED_RISKS,
    Cancelled,
    EngineError,
    PolicyDenied,
    SecurityContext,
    ToolCallRequest,
    ToolDefinition,
    ToolNotFound,
    ToolResult,
    ToolTimeout,
    ToolValidationError,
)
from app.snapshot import AgentSnapshot
from app.tools.base import Tool, ToolContext, ToolOutput, redact_arguments, summarize

log = logging.getLogger(__name__)

TRUNCATION_NOTE = "\n[saída cortada pelo limite de tamanho]"


def scope(name: str) -> str:
    return f"tool:{name}"


def killswitch_key(name: str) -> str:
    return f"killswitch:tool:{name}"


@dataclass(frozen=True, slots=True)
class ToolOutcome:
    result: ToolResult
    tool_version: str
    arguments: dict[str, Any]  # já com redaction
    summary: str
    duration_ms: int


type CancelCheck = Callable[[], Awaitable[None]]


class ToolRuntime:
    def __init__(self, tools: dict[str, Tool], redis: Redis) -> None:
        self._tools = tools
        self._redis = redis
        self._validators = {
            name: Draft202012Validator(t.definition.input_schema) for name, t in tools.items()
        }

    def get(self, name: str) -> Tool | None:
        return self._tools.get(name)

    async def available(
        self, agent: AgentSnapshot, sec: SecurityContext, *, supports_tools: bool
    ) -> list[ToolDefinition]:
        if not supports_tools:
            return []
        candidates = [t.name for t in agent.tools if self._statically_allowed(t.name, sec)]
        if not candidates:
            return []
        blocked = await self._redis.mget([killswitch_key(n) for n in candidates])
        return [
            self._tools[n].definition
            for n, flag in zip(candidates, blocked, strict=True)
            if not flag
        ]

    def _statically_allowed(self, name: str, sec: SecurityContext) -> bool:
        tool = self._tools.get(name)
        return (
            tool is not None
            and tool.definition.risk in MVP_ALLOWED_RISKS
            and scope(name) in sec.scopes
        )

    async def authorize(self, name: str, agent: AgentSnapshot, sec: SecurityContext) -> Tool:
        tool = self._tools.get(name)
        enabled = any(t.name == name for t in agent.tools)
        if tool is None or not enabled:
            raise ToolNotFound(f"a ferramenta {name[:64]} não está disponível para este agente")
        if not self._statically_allowed(name, sec):
            raise PolicyDenied(f"a ferramenta {name} não está autorizada nesta execução")
        if await self._redis.exists(killswitch_key(name)):
            raise PolicyDenied(f"a ferramenta {name} foi desativada pelo administrador")
        return tool

    def config_for(self, name: str, agent: AgentSnapshot) -> dict[str, Any]:
        for t in agent.tools:
            if t.name == name:
                return dict(t.config)
        return {}

    def redact(self, call: ToolCallRequest) -> dict[str, Any]:
        tool = self._tools.get(call.name)
        if tool is not None and tool.redact is not None:
            return tool.redact(call.arguments)
        return redact_arguments(call.arguments)

    async def run(
        self,
        call: ToolCallRequest,
        *,
        agent: AgentSnapshot,
        ctx: ToolContext,
        check_cancel: CancelCheck,
        poll_seconds: float = 0.25,
    ) -> ToolOutcome:
        started = time.monotonic()
        arguments = self.redact(call)
        version = "?"
        try:
            tool = await self.authorize(call.name, agent, ctx.sec)
            version = tool.definition.version
            self._validate(call)
            output = await self._execute(tool, call, ctx, check_cancel, poll_seconds)
        except Cancelled:
            raise  # pedido de interrupção: encerra o Run, não é erro da ferramenta
        except EngineError as exc:
            message = exc.safe_message or "a ferramenta falhou"
            return ToolOutcome(
                result=ToolResult(
                    tool_call_id=call.id, ok=False, content=f"Erro: {message}", error_code=exc.code
                ),
                tool_version=version,
                arguments=arguments,
                summary=summarize(f"Erro: {message}"),
                duration_ms=_elapsed(started),
            )
        except Exception:
            log.exception("erro inesperado na ferramenta", extra={"tool": call.name})
            return ToolOutcome(
                result=ToolResult(
                    tool_call_id=call.id,
                    ok=False,
                    content="Erro: a ferramenta falhou",
                    error_code="tool_execution_failed",
                ),
                tool_version=version,
                arguments=arguments,
                summary="Erro: a ferramenta falhou",
                duration_ms=_elapsed(started),
            )
        limit = tool.definition.max_output_chars
        content, truncated = output.content, False
        if len(content) > limit:
            content, truncated = content[:limit] + TRUNCATION_NOTE, True
        return ToolOutcome(
            result=ToolResult(tool_call_id=call.id, ok=True, content=content, truncated=truncated),
            tool_version=version,
            arguments=arguments,
            summary=output.summary,
            duration_ms=_elapsed(started),
        )

    def _validate(self, call: ToolCallRequest) -> None:
        errors = sorted(
            self._validators[call.name].iter_errors(call.arguments), key=lambda e: list(e.path)
        )
        if errors:
            first = errors[0]
            where = ".".join(str(p) for p in first.path) or "argumentos"
            raise ToolValidationError(f"{where}: {first.message[:200]}")

    async def _execute(
        self,
        tool: Tool,
        call: ToolCallRequest,
        ctx: ToolContext,
        check_cancel: CancelCheck,
        poll_seconds: float,
    ) -> ToolOutput:
        """Executa com timeout, conferindo o pedido de interrupção enquanto espera."""
        task = asyncio.create_task(tool.run(call.arguments, ctx))
        deadline = time.monotonic() + tool.definition.timeout_seconds
        try:
            while True:
                left = deadline - time.monotonic()
                if left <= 0:
                    raise ToolTimeout("a ferramenta passou do tempo limite")
                done, _ = await asyncio.wait({task}, timeout=min(poll_seconds, left))
                if done:
                    return task.result()
                await check_cancel()
        finally:
            if not task.done():
                task.cancel()
                # Período de graça curto: um resultado tardio é descartado (13.2).
                await asyncio.wait({task}, timeout=5)


def _elapsed(started: float) -> int:
    return int((time.monotonic() - started) * 1000)
