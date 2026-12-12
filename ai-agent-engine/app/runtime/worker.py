"""Execução de um Run de conversa ou de tarefa (spec, seções 6, 7, 12 e 13).

Loop da seção 7: monta o contexto, chama o modelo com streaming e, se ele
pedir ferramentas, executa cada uma num Step próprio (em sequência) e chama
o modelo de novo com os resultados. Se a resposta for cortada por tamanho,
pede continuação uma vez. O checkpoint de cada Step guarda as mensagens do
Run, para uma retomada continuar do ponto certo. A transição final é feita
por compare-and-set.

As mensagens de ferramenta ficam só no checkpoint e em tool_executions; a
conversa guarda a resposta final (o que o usuário viu).
"""

import asyncio
import logging
import time
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import UTC, datetime
from decimal import ROUND_HALF_UP, Decimal
from typing import Any, cast
from uuid import UUID

import httpx
from redis.asyncio import Redis

from app.contracts import (
    ApprovalExpired,
    BudgetExceeded,
    Cancelled,
    ChatMessage,
    ChatRequest,
    ContextError,
    EngineError,
    FinishReason,
    GenerationParams,
    LimitExceeded,
    Limits,
    ProviderRateLimited,
    ProviderUnavailable,
    Role,
    RunStatus,
    SecurityContext,
    StepStatus,
    TimedOut,
    ToolCallRequest,
    ToolDefinition,
    ToolErrorLimit,
    ToolResult,
    UnsafeResume,
    Usage,
)
from app.providers import ProviderConfig, StreamingProvider, make_provider, stream_with_retry
from app.providers.base import ProviderType
from app.providers.circuit import CircuitBreaker
from app.runtime import context_builder
from app.runtime.budget import OrgBudget
from app.runtime.commands import RunStartCommand
from app.runtime.events import EventPublisher
from app.security.credentials import CredentialUnavailable, Keyring
from app.security.egress import EgressPolicy
from app.snapshot import AgentSnapshot, SnapshotModel
from app.store import ApprovalRequest, ModelRow, Store, ToolExecution
from app.tools.base import ToolContext
from app.tools.policy import payload_hash, preview_arguments, requires_approval
from app.tools.runtime import ToolOutcome, ToolRuntime

log = logging.getLogger(__name__)

DELTA_FLUSH_SECONDS = 0.05
CANCEL_POLL_SECONDS = 0.25
CONTINUE_PROMPT = "Continue exatamente de onde parou, sem repetir o que já escreveu."
MTOK = Decimal(1_000_000)
# Erros de ferramenta seguidos que encerram o Run (spec, seção 7).
MAX_CONSECUTIVE_TOOL_ERRORS = 3
# Validade de um pedido de aprovação (spec, 9.6).
APPROVAL_TTL_SECONDS = 24 * 3600
SEGMENT_SEPARATOR = "\n\n"


class _Paused(Exception):
    """O Run parou à espera de uma decisão; o worker solta o Run sem encerrá-lo."""


class ModelUnavailable(EngineError):
    code = "model_unavailable"


SAFE_MESSAGES = {
    "cancelled": "A execução foi interrompida.",
    "timed_out": "A execução passou do tempo limite.",
    "internal_error": "Ocorreu um erro interno ao executar o agente.",
}


type ProviderFactory = Callable[[ProviderConfig, httpx.AsyncClient], StreamingProvider]


@dataclass
class Progress:
    """O que já foi produzido no Run, para salvar a resposta parcial ao interromper."""

    committed: str = ""  # texto de Steps concluídos
    streaming: str = ""  # texto do Step em andamento

    @property
    def text(self) -> str:
        return self.committed + self.streaming


@dataclass
class _Totals:
    input_tokens: int
    output_tokens: int
    cost_usd: Decimal
    decrypted: set[UUID] = field(default_factory=set)


@dataclass(frozen=True)
class _Target:
    row: ModelRow
    snapshot: SnapshotModel
    api_key: str | None


@dataclass
class _LoopState:
    """Estado do loop, salvo no checkpoint de cada Step."""

    turns: list[ChatMessage] = field(default_factory=list)
    iterations: int = 0
    tool_calls: int = 0
    tool_errors: int = 0
    continued: bool = False

    @classmethod
    def load(cls, state: dict[str, Any]) -> _LoopState:
        return cls(
            turns=[ChatMessage.model_validate(m) for m in state.get("turns") or []],
            iterations=int(state.get("iterations") or 0),
            tool_calls=int(state.get("tool_calls") or 0),
            tool_errors=int(state.get("tool_errors") or 0),
            continued=bool(state.get("continued")),
        )

    def dump(self, output: str, done: bool) -> dict[str, Any]:
        return {
            "output": output,
            "done": done,
            "iterations": self.iterations,
            "tool_calls": self.tool_calls,
            "tool_errors": self.tool_errors,
            "continued": self.continued,
            "turns": [m.model_dump(mode="json", exclude_defaults=True) for m in self.turns],
        }

    def pending_calls(self) -> list[ToolCallRequest]:
        """Ferramentas pedidas pelo último passo do modelo que ainda não têm resultado."""
        for i in range(len(self.turns) - 1, -1, -1):
            m = self.turns[i]
            if m.role == Role.ASSISTANT and m.tool_calls:
                answered = {t.tool_call_id for t in self.turns[i + 1 :] if t.role == Role.TOOL}
                return [c for c in m.tool_calls if c.id not in answered]
            if m.role == Role.ASSISTANT:
                return []
        return []


class RunWorker:
    def __init__(
        self,
        *,
        store: Store,
        events: EventPublisher,
        redis: Redis,
        keyring: Keyring,
        egress: EgressPolicy,
        worker_id: str,
        lease_seconds: int,
        heartbeat_seconds: float,
        tools: ToolRuntime | None = None,
        breaker: CircuitBreaker | None = None,
        budget: OrgBudget | None = None,
        provider_factory: ProviderFactory = make_provider,
        retry_base_delay: float = 1.0,
        tool_poll_seconds: float = CANCEL_POLL_SECONDS,
    ) -> None:
        self._store = store
        self._events = events
        self._redis = redis
        self._keyring = keyring
        self._egress = egress
        self._worker_id = worker_id
        self._lease = lease_seconds
        self._heartbeat = heartbeat_seconds
        self._tools = tools or ToolRuntime({}, redis)
        self._breaker = breaker or CircuitBreaker(redis)
        self._budget = budget or OrgBudget(redis)
        self._provider_factory = provider_factory
        self._retry_base_delay = retry_base_delay
        self._tool_poll = tool_poll_seconds

    # ------------------------------------------------------------ entrada

    async def execute(self, cmd: RunStartCommand, sec: SecurityContext) -> None:
        kind = cmd.task.kind
        if (kind == "conversation_message" and cmd.task.input_message_id is None) or (
            kind == "task" and cmd.task.task_id is None
        ):
            log.warning("comando sem a referência da tarefa", extra={"run_id": str(cmd.run_id)})
            return
        acquired = await self._store.acquire(sec, cmd.run_id, self._worker_id, self._lease)
        if acquired is None:
            # Já terminou, outro worker está com o lease, ou passou do prazo
            # (o dispatcher do Go marca timed_out).
            log.info("run não adquirido", extra={"run_id": str(cmd.run_id)})
            return
        # O vínculo do Run (conversa ou tarefa) vem do banco, não do comando.
        if (kind == "task") != (acquired.task_id is not None):
            log.warning("tipo do comando não bate com o run", extra={"run_id": str(cmd.run_id)})
            return
        run = _RunContext(
            cmd=cmd,
            sec=sec,
            conversation_id=acquired.conversation_id,
            task_id=acquired.task_id,
            correlation_id=acquired.correlation_id,
        )
        await self._emit(run, "run.status_changed", {"status": RunStatus.RUNNING.value})

        progress = Progress()
        totals = _Totals(acquired.input_tokens, acquired.output_tokens, acquired.cost_usd)
        main = asyncio.current_task()
        assert main is not None
        # Lease perdido e prazo vencido interrompem a tarefa por cancelamento;
        # as flags dizem o motivo, sem depender da contagem de cancelamentos
        # do asyncio (que uma biblioteca pode alterar ao tratar o cancelamento).
        lost = asyncio.Event()
        expired = asyncio.Event()
        heartbeat = asyncio.create_task(self._keep_lease(run, main, lost))
        watchdog = _deadline_watchdog(acquired.deadline, main, expired)
        try:
            await self._run(run, acquired.resumed, progress, totals)
        except _Paused:
            log.info("run aguardando aprovação", extra={"run_id": str(cmd.run_id)})
        except asyncio.CancelledError:
            if lost.is_set():
                log.warning("lease perdido; run abandonado", extra={"run_id": str(cmd.run_id)})
                return
            if not expired.is_set():
                raise  # desligamento do processo: o dispatcher retoma o Run depois
            main.uncancel()
            await self._end(run, RunStatus.TIMED_OUT, TimedOut(), progress)
        except Cancelled as exc:
            await self._end(run, RunStatus.CANCELLED, exc, progress)
        except EngineError as exc:
            await self._end(run, RunStatus.FAILED, exc, progress)
        except Exception:
            log.exception("erro inesperado no run", extra={"run_id": str(cmd.run_id)})
            await self._end(run, RunStatus.FAILED, EngineError(), progress, code="internal_error")
        finally:
            heartbeat.cancel()
            if watchdog is not None:
                watchdog.cancel()

    # --------------------------------------------------------------- loop

    async def _run(
        self, run: _RunContext, resumed: bool, progress: Progress, totals: _Totals
    ) -> None:
        sec, cmd = run.sec, run.cmd
        raw = await self._store.load_snapshot(sec, cmd.agent_version_id)
        if raw is None:
            raise ContextError("versão do agente não encontrada")
        agent = AgentSnapshot.parse(raw)
        run.agent_id = agent.agent_id

        if resumed:
            open_steps = await self._store.fail_open_steps(sec, cmd.run_id, "worker_lost")
            for step in open_steps:
                tool = self._tools.get(step.tool_name or "") if step.type == "tool_call" else None
                if step.type == "tool_call" and (tool is None or not tool.resume_safe):
                    # Não se sabe se a ferramenta chegou a agir (spec, 12.3).
                    raise UnsafeResume(
                        "A execução caiu durante uma ferramenta que não pode ser repetida."
                    )
        # Também na volta de uma aprovação, quando o Run chega como queued.
        state: dict[str, Any] = await self._store.load_checkpoint(sec, cmd.run_id) or {}
        progress.committed = str(state.get("output", ""))

        if not state.get("done"):
            history = await self._history(run)
            await self._loop(run, agent, history, _LoopState.load(state), progress, totals)
        await self._deliver(run, progress.text)
        await self._finish(run, RunStatus.SUCCEEDED)

    async def _history(self, run: _RunContext) -> list[ChatMessage]:
        if run.task_id is not None:
            text = await self._store.task_input(run.sec, run.task_id)
            if text is None:
                raise ContextError("tarefa não encontrada")
            return [ChatMessage(role=Role.USER, content=text)]
        assert run.conversation_id is not None
        input_id = run.cmd.task.input_message_id
        assert input_id is not None
        history = await self._store.conversation_history(run.sec, run.conversation_id, input_id)
        if not history or history[-1].id != input_id:
            raise ContextError("mensagem do usuário não encontrada")
        return [ChatMessage(role=Role(m.role), content=m.content) for m in history]

    async def _loop(
        self,
        run: _RunContext,
        agent: AgentSnapshot,
        history: list[ChatMessage],
        loop: _LoopState,
        progress: Progress,
        totals: _Totals,
    ) -> None:
        primary = await self._target(run, agent.model)
        fallback = await self._target(run, agent.fallback_model) if agent.fallback_model else None
        caps = agent.model.capabilities
        max_out = min(agent.generation.max_output_tokens, caps.max_output_tokens)
        tools = await self._tools.available(agent, run.sec, supports_tools=caps.supports_tools)
        untrusted_id = context_builder.new_untrusted_id()
        if progress.committed and not loop.turns:
            # Checkpoint anterior às ferramentas, cortado por tamanho: continua.
            loop.turns = [
                ChatMessage(role=Role.ASSISTANT, content=progress.committed),
                ChatMessage(role=Role.USER, content=CONTINUE_PROMPT),
            ]
            loop.continued = True
        limits = run.cmd.limits

        while True:
            for call in loop.pending_calls():
                await self._tool_step(run, agent, call, loop, progress)

            loop.iterations += 1
            if loop.iterations > limits.max_iterations:
                raise LimitExceeded("limite de iterações do agente atingido")
            await self._guard(run, primary)
            messages = context_builder.build(
                agent,
                history,
                context_window=caps.context_window,
                max_output_tokens=max_out,
                run_messages=loop.turns,
                tools=tools,
                untrusted_id=untrusted_id,
                task=run.task_id is not None,
            )
            est_in = sum(context_builder.message_tokens(m) for m in messages)
            est_in += context_builder.tools_tokens(tools)
            self._check_budget(primary, est_in, max_out, limits, totals)
            reservation = await self._reserve(run, primary, est_in, max_out)

            step_id, seq = await self._store.start_step(
                run.sec, run.cmd.run_id, type="model_call", model=primary.row.name
            )
            try:
                try:
                    text, finish, usage, used, calls = await self._call(
                        run,
                        primary,
                        fallback,
                        messages,
                        tools,
                        agent,
                        max_out,
                        _Stream(step_id, progress, separate=_after_tool(loop.turns)),
                    )
                except BaseException as exc:
                    code = exc.code if isinstance(exc, EngineError) else "interrupted"
                    await self._store.finish_step(
                        run.sec, step_id, StepStatus.FAILED, error_code=code
                    )
                    raise
                await self._account(run, step_id, used, usage, totals)
            finally:
                if reservation is not None:
                    await self._budget.release(reservation)

            progress.committed += text
            progress.streaming = ""
            done = False
            if calls:
                loop.turns.append(
                    ChatMessage(role=Role.ASSISTANT, content=text or None, tool_calls=calls)
                )
            elif finish == FinishReason.LENGTH and not loop.continued:
                loop.continued = True
                loop.turns += [
                    ChatMessage(role=Role.ASSISTANT, content=text),
                    ChatMessage(role=Role.USER, content=CONTINUE_PROMPT),
                ]
            else:
                done = True
            await self._store.finish_step(
                run.sec,
                step_id,
                StepStatus.SUCCEEDED,
                checkpoint=(run.cmd.run_id, seq, loop.dump(progress.committed, done)),
            )
            if done:
                return

    async def _tool_step(
        self,
        run: _RunContext,
        agent: AgentSnapshot,
        call: ToolCallRequest,
        loop: _LoopState,
        progress: Progress,
    ) -> None:
        await self._guard(run)
        if loop.tool_calls >= run.cmd.limits.max_tool_calls:
            raise LimitExceeded("limite de chamadas de ferramenta da execução atingido")
        name = call.name[:64]
        refused = await self._approval(run, agent, call)
        step_id, seq = await self._store.start_step(
            run.sec, run.cmd.run_id, type="tool_call", tool_name=name
        )
        await self._emit(
            run,
            "tool.called",
            {"tool_call_id": call.id, "name": name, "arguments": self._tools.redact(call)},
        )
        ctx = ToolContext(
            sec=run.sec,
            run_id=run.cmd.run_id,
            agent_id=agent.agent_id,
            conversation_id=run.conversation_id,
            task_id=run.task_id,
            config=self._tools.config_for(call.name, agent),
        )
        try:
            outcome = refused or await self._tools.run(
                call,
                agent=agent,
                ctx=ctx,
                check_cancel=lambda: self._check_cancel(run),
                poll_seconds=self._tool_poll,
            )
        except BaseException as exc:
            code = exc.code if isinstance(exc, EngineError) else "interrupted"
            await self._store.finish_step(run.sec, step_id, StepStatus.FAILED, error_code=code)
            raise
        result = outcome.result
        loop.tool_calls += 1
        if result.ok:
            loop.tool_errors = 0
        elif result.error_code != "rejected":  # recusa do usuário não é falha da ferramenta
            loop.tool_errors += 1
        loop.turns.append(
            ChatMessage(
                role=Role.TOOL,
                content=result.content,
                tool_call_id=call.id,
                name=name,
                trusted=False,
            )
        )
        await self._store.finish_step(
            run.sec,
            step_id,
            StepStatus.SUCCEEDED if result.ok else StepStatus.FAILED,
            error_code=result.error_code,
            checkpoint=(run.cmd.run_id, seq, loop.dump(progress.committed, False)),
            tool=ToolExecution(
                run_id=run.cmd.run_id,
                tool_name=name,
                tool_version=outcome.tool_version,
                arguments=outcome.arguments,
                summary=outcome.summary,
                ok=result.ok,
                error_code=result.error_code,
                duration_ms=outcome.duration_ms,
            ),
        )
        data: dict[str, Any] = {
            "tool_call_id": call.id,
            "name": name,
            "ok": result.ok,
            "summary": outcome.summary,
        }
        if result.error_code:
            data["error_code"] = result.error_code
        await self._emit(run, "tool.completed", data)
        if loop.tool_errors >= MAX_CONSECUTIVE_TOOL_ERRORS:
            raise ToolErrorLimit("As ferramentas do agente falharam várias vezes seguidas.")

    async def _approval(
        self, run: _RunContext, agent: AgentSnapshot, call: ToolCallRequest
    ) -> ToolOutcome | None:
        """None: pode executar. Um resultado: a ferramenta foi recusada.

        Sem decisão ainda, cria o pedido, pausa o Run e levanta _Paused.
        """
        tool = self._tools.get(call.name)
        enabled = tool is not None and any(t.name == call.name for t in agent.tools)
        if tool is None or not enabled:
            return None  # run() devolve tool_not_found
        definition = tool.definition
        if not requires_approval(definition.risk, agent.autonomy_level):
            return None
        digest = payload_hash(
            tool=definition.name,
            version=definition.version,
            arguments=call.arguments,
            run_id=run.cmd.run_id,
            tool_call_id=call.id,
        )
        row = await self._store.get_approval(run.sec, run.cmd.run_id, call.id)
        if row is not None and row.status == "approved":
            if row.payload_hash == digest:
                return None
            return self._refused(call, definition.version, "o pedido mudou depois da aprovação")
        if row is not None and row.status in ("rejected", "cancelled"):
            reason = (
                f"o usuário recusou esta ação. Motivo: {row.reason}"
                if row.reason
                else ("o usuário recusou esta ação")
            )
            return self._refused(call, definition.version, reason)
        if row is not None and row.status == "expired":
            raise ApprovalExpired("O pedido de aprovação venceu sem decisão.")

        preview = preview_arguments(call.arguments)
        approval_id = await self._store.pause_for_approval(
            run.sec,
            self._worker_id,
            ApprovalRequest(
                run_id=run.cmd.run_id,
                agent_id=agent.agent_id,
                conversation_id=run.conversation_id,
                task_id=run.task_id,
                tool_call_id=call.id[:128],
                tool_name=definition.name,
                tool_version=definition.version,
                risk=definition.risk.value,
                arguments_preview=preview,
                payload_hash=digest,
                ttl_seconds=APPROVAL_TTL_SECONDS,
            ),
        )
        if approval_id is not None:
            await self._emit(
                run,
                "approval.requested",
                {
                    "approval_id": str(approval_id),
                    "tool_call_id": call.id,
                    "name": definition.name,
                    "risk": definition.risk.value,
                    "arguments": preview,
                },
            )
            await self._emit(
                run, "run.status_changed", {"status": RunStatus.WAITING_FOR_APPROVAL.value}
            )
        raise _Paused()

    def _refused(self, call: ToolCallRequest, version: str, reason: str) -> ToolOutcome:
        return ToolOutcome(
            result=ToolResult(
                tool_call_id=call.id,
                ok=False,
                content=f"Ferramenta não executada: {reason}.",
                error_code="rejected",
            ),
            tool_version=version,
            arguments=self._tools.redact(call),
            summary="recusada pelo usuário",
            duration_ms=0,
        )

    async def _call(
        self,
        run: _RunContext,
        primary: _Target,
        fallback: _Target | None,
        messages: list[ChatMessage],
        tools: list[ToolDefinition],
        agent: AgentSnapshot,
        max_out: int,
        out: _Stream,
    ) -> tuple[str, FinishReason, Usage, _Target, list[ToolCallRequest]]:
        try:
            text, finish, usage, calls = await self._stream(
                run, primary, messages, tools, agent, max_out, out
            )
            return text, finish, usage, primary, calls
        except ProviderUnavailable, ProviderRateLimited:
            # Fallback só antes de qualquer texto chegar ao cliente (spec, 8.2 e 8.3).
            if fallback is None or out.progress.streaming:
                raise
        await self._guard(run, fallback)
        caps = fallback.snapshot.capabilities
        text, finish, usage, calls = await self._stream(
            run,
            fallback,
            messages,
            tools if caps.supports_tools else [],
            agent,
            min(max_out, caps.max_output_tokens),
            out,
        )
        return text, finish, usage, fallback, calls

    async def _stream(
        self,
        run: _RunContext,
        target: _Target,
        messages: list[ChatMessage],
        tools: list[ToolDefinition],
        agent: AgentSnapshot,
        max_out: int,
        out: _Stream,
    ) -> tuple[str, FinishReason, Usage, list[ToolCallRequest]]:
        row = target.row
        step_id, progress = out.step_id, out.progress
        self._egress.check_url(row.base_url)
        await self._breaker.check(row.provider_id)
        request = ChatRequest(
            model=row.name,
            messages=messages,
            tools=tools,
            params=GenerationParams(
                temperature=agent.generation.temperature,
                top_p=agent.generation.top_p,
                max_output_tokens=max_out,
            ),
            timeout_seconds=float(row.timeout_seconds),
        )
        finish = FinishReason.STOP
        usage: Usage | None = None
        calls: list[ToolCallRequest] = []
        pending: list[str] = []
        last_flush = last_cancel_check = time.monotonic()
        try:
            async with self._egress.client(httpx.Timeout(row.timeout_seconds, connect=5)) as client:
                config = ProviderConfig(
                    _provider_type(row), row.base_url, target.api_key, float(row.timeout_seconds)
                )
                provider = self._provider_factory(config, client)
                async for chunk in stream_with_retry(
                    provider, request, base_delay=self._retry_base_delay
                ):
                    if chunk.delta_text:
                        delta = chunk.delta_text
                        if (
                            out.separate
                            and not progress.streaming
                            and _needs_separator(progress.committed)
                        ):
                            # Novo trecho depois de uma ferramenta: separa do anterior.
                            delta = SEGMENT_SEPARATOR + delta
                        progress.streaming += delta
                        pending.append(delta)
                    if chunk.finish_reason:
                        finish = chunk.finish_reason
                    if chunk.usage:
                        usage = chunk.usage
                    if chunk.tool_calls:
                        calls.extend(chunk.tool_calls)
                    now = time.monotonic()
                    if pending and now - last_flush >= DELTA_FLUSH_SECONDS:
                        await self._emit(
                            run,
                            "message.delta",
                            {"text": "".join(pending), "step_id": str(step_id)},
                        )
                        pending.clear()
                        last_flush = now
                    if now - last_cancel_check >= CANCEL_POLL_SECONDS:
                        last_cancel_check = now
                        await self._check_cancel(run)
        except ProviderUnavailable, ProviderRateLimited:
            await self._breaker.failure(row.provider_id)
            raise
        await self._breaker.success(row.provider_id)
        if pending:
            await self._emit(
                run, "message.delta", {"text": "".join(pending), "step_id": str(step_id)}
            )
        text = progress.streaming
        if usage is None or (usage.estimated and usage.input_tokens == 0):
            usage = Usage(
                input_tokens=sum(context_builder.message_tokens(m) for m in messages),
                output_tokens=context_builder.estimate_tokens(text),
                estimated=True,
            )
        return text, finish, usage, calls

    # ----------------------------------------------------------- políticas

    async def _guard(self, run: _RunContext, target: _Target | None = None) -> None:
        """Cancelamento e kill switches antes de cada Step (spec, 13.2 e 13.4)."""
        await self._check_cancel(run)
        keys = [
            f"killswitch:org:{run.sec.organization_id}",
            f"killswitch:agent:{run.agent_id}",
        ]
        if target is not None:
            keys.append(f"killswitch:provider:{target.row.provider_id}")
        flags = await self._redis.mget(keys)
        if flags[0] or flags[1]:
            raise Cancelled("a execução foi bloqueada pelo administrador")
        if target is not None and flags[2]:
            raise ProviderUnavailable("o provedor está desativado pelo administrador")

    async def _check_cancel(self, run: _RunContext) -> None:
        if await self._redis.exists(f"cancel:{run.cmd.run_id}"):
            raise Cancelled(SAFE_MESSAGES["cancelled"])

    def _check_budget(
        self,
        target: _Target,
        est_in: int,
        max_out: int,
        limits: Limits,
        totals: _Totals,
    ) -> None:
        """Limites do Run antes de cada chamada (spec, 13.1)."""
        if totals.input_tokens + totals.output_tokens + est_in + max_out > limits.max_total_tokens:
            raise LimitExceeded("limite de tokens da execução atingido")
        if totals.cost_usd + _cost(target.row, est_in, max_out) > limits.max_cost_usd:
            raise BudgetExceeded("limite de custo da execução atingido")

    async def _reserve(
        self, run: _RunContext, target: _Target, est_in: int, max_out: int
    ) -> str | None:
        """Reserva o custo máximo contra o limite mensal da organização (13.1)."""
        amount = _cost(target.row, est_in, max_out)
        if amount <= 0:
            return None  # modelo sem preço (ex.: local): só os tokens são contados
        budget, spent = await self._store.org_month_spend(run.sec)
        if budget is None:
            return None
        return await self._budget.reserve(
            run.sec.organization_id,
            budget=budget,
            spent=spent,
            amount=amount,
            ttl_seconds=target.row.timeout_seconds * 3 + 60,
        )

    async def _account(
        self, run: _RunContext, step_id: UUID, target: _Target, usage: Usage, totals: _Totals
    ) -> None:
        cost = _cost(target.row, usage.input_tokens, usage.output_tokens)
        await self._store.record_usage(
            run.sec,
            run_id=run.cmd.run_id,
            step_id=step_id,
            agent_id=run.agent_id,  # type: ignore[arg-type]
            provider_id=target.row.provider_id,
            model=target.row.name,
            input_tokens=usage.input_tokens,
            output_tokens=usage.output_tokens,
            cost_usd=cost,
            estimated=usage.estimated,
        )
        totals.input_tokens += usage.input_tokens
        totals.output_tokens += usage.output_tokens
        totals.cost_usd += cost
        await self._emit(
            run,
            "usage.recorded",
            {
                "input_tokens": usage.input_tokens,
                "output_tokens": usage.output_tokens,
                "cost_usd": str(cost),
                "estimated": usage.estimated,
            },
        )

    # ----------------------------------------------------------- modelos

    async def _target(self, run: _RunContext, model: SnapshotModel) -> _Target:
        row = await self._store.load_model(run.sec, model.id)
        if row is None or not row.enabled:
            raise ModelUnavailable("o modelo do agente está desativado ou foi removido")
        api_key = None
        if row.credential_id is not None:
            cred = await self._store.load_credential(run.sec, row.credential_id)
            if cred is None:
                raise CredentialUnavailable("a credencial do provedor foi removida")
            api_key = self._keyring.open(
                key_id=cred.key_id,
                nonce=cred.nonce,
                ciphertext=cred.ciphertext,
                organization_id=run.sec.organization_id,
                credential_id=row.credential_id,
            )
            await self._store.audit(
                run.sec,
                action="credential.decrypt",
                resource_type="credential",
                resource_id=row.credential_id,
                outcome="succeeded",
                actor_id=run.agent_id,
                correlation_id=run.correlation_id,
                metadata={
                    "reason": "run",
                    "run_id": str(run.cmd.run_id),
                    "provider_id": str(row.provider_id),
                },
            )
        return _Target(row=row, snapshot=model, api_key=api_key)

    # ------------------------------------------------------------ lease

    async def _keep_lease(
        self, run: _RunContext, main: asyncio.Task[Any], lost: asyncio.Event
    ) -> None:
        while True:
            await asyncio.sleep(self._heartbeat)
            try:
                ok = await self._store.heartbeat(
                    run.sec, run.cmd.run_id, self._worker_id, self._lease
                )
            except Exception:
                log.exception("falha ao renovar o lease", extra={"run_id": str(run.cmd.run_id)})
                continue
            if not ok:
                lost.set()
                main.cancel()
                return

    # --------------------------------------------------------- término

    async def _deliver(self, run: _RunContext, text: str) -> None:
        """Grava a resposta: mensagem na conversa ou resultado da tarefa."""
        if run.task_id is not None:
            await self._store.set_task_result(run.sec, run.task_id, text)
            return
        assert run.conversation_id is not None
        message = await self._store.insert_assistant_message(
            run.sec,
            conversation_id=run.conversation_id,
            run_id=run.cmd.run_id,
            content=text,
            correlation_id=run.correlation_id,
        )
        await self._emit(run, "message.completed", {"message": _message_json(message)})

    async def _end(
        self,
        run: _RunContext,
        status: RunStatus,
        exc: EngineError,
        progress: Progress,
        code: str | None = None,
    ) -> None:
        code = code or exc.code
        message = exc.safe_message or SAFE_MESSAGES.get(code, "A execução falhou.")
        # Salva o que já foi gerado, para o histórico mostrar o que o usuário viu.
        if progress.text and status in (RunStatus.CANCELLED, RunStatus.TIMED_OUT):
            await self._deliver(run, progress.text)
        if status == RunStatus.FAILED:
            await self._emit(
                run, "run.error", {"code": code, "message": message, "retryable": exc.retryable}
            )
        await self._finish(
            run, status, code=None if status == RunStatus.SUCCEEDED else code, message=message
        )

    async def _finish(
        self,
        run: _RunContext,
        status: RunStatus,
        code: str | None = None,
        message: str | None = None,
    ) -> None:
        ok = await self._store.finish(
            run.sec, run.cmd.run_id, self._worker_id, status, code, message
        )
        if not ok:
            log.warning(
                "transição final recusada (estado já mudou)", extra={"run_id": str(run.cmd.run_id)}
            )
            return
        data: dict[str, Any] = {"status": status.value}
        if code:
            data["error_code"] = code
        await self._emit(run, "run.status_changed", data)
        await self._store.audit(
            run.sec,
            action=f"run.{status.value}",
            resource_type="run",
            resource_id=run.cmd.run_id,
            outcome="succeeded" if status == RunStatus.SUCCEEDED else "failed",
            actor_id=run.agent_id,
            correlation_id=run.correlation_id,
            metadata={"error_code": code} if code else {},
        )

    async def _emit(self, run: _RunContext, type: str, data: dict[str, Any]) -> None:
        if run.conversation_id is None:
            return  # tarefas são acompanhadas pelo Postgres (GET /tasks/{id})
        try:
            await self._events.publish(
                conversation_id=run.conversation_id, run_id=run.cmd.run_id, type=type, data=data
            )
        except Exception:
            # Eventos são melhor esforço: a verdade fica no Postgres.
            log.exception("falha ao publicar evento", extra={"run_id": str(run.cmd.run_id)})


@dataclass
class _RunContext:
    cmd: RunStartCommand
    sec: SecurityContext
    conversation_id: UUID | None
    task_id: UUID | None
    correlation_id: str
    agent_id: UUID | None = None


@dataclass(frozen=True)
class _Stream:
    """Destino do texto de uma chamada ao modelo."""

    step_id: UUID
    progress: Progress
    separate: bool  # o trecho anterior terminou numa ferramenta


def _after_tool(turns: list[ChatMessage]) -> bool:
    return bool(turns) and turns[-1].role == Role.TOOL


def _needs_separator(committed: str) -> bool:
    return bool(committed) and not committed.endswith(("\n", " "))


def _cost(row: ModelRow, input_tokens: int, output_tokens: int) -> Decimal:
    raw = (
        Decimal(input_tokens) * row.input_price_per_mtok
        + Decimal(output_tokens) * row.output_price_per_mtok
    ) / MTOK
    return raw.quantize(Decimal("0.000001"), rounding=ROUND_HALF_UP)


def _provider_type(row: ModelRow) -> ProviderType:
    if row.provider_type not in ("openai_compatible", "ollama"):
        raise ModelUnavailable("tipo de provedor não suportado")
    return cast("ProviderType", row.provider_type)


def _deadline_watchdog(
    deadline: datetime | None, main: asyncio.Task[Any], expired: asyncio.Event
) -> asyncio.TimerHandle | None:
    if deadline is None:
        return None

    def fire() -> None:
        expired.set()
        main.cancel()

    delay = max(0.0, (deadline - datetime.now(UTC)).total_seconds())
    return asyncio.get_running_loop().call_later(delay, fire)


def _message_json(m: Any) -> dict[str, Any]:
    return {
        "id": str(m.id),
        "conversation_id": str(m.conversation_id),
        "role": m.role,
        "content": m.content,
        "tool_calls": [],
        "run_id": str(m.run_id) if m.run_id else None,
        "created_at": m.created_at.isoformat(),
    }
