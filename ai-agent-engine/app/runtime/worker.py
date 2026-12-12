"""Execução de um Run de conversa (spec, seções 6, 7, 12 e 13).

Nesta etapa o loop não tem ferramentas: monta o contexto, chama o modelo com
streaming (pedindo continuação uma vez se a resposta for cortada por
tamanho), grava consumo, checkpoint e a mensagem do assistente, e faz a
transição final por compare-and-set. Ferramentas e memórias entram na
fatia 5.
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
    Usage,
)
from app.providers import ProviderConfig, StreamingProvider, make_provider, stream_with_retry
from app.providers.base import ProviderType
from app.runtime import context_builder
from app.runtime.commands import RunStartCommand
from app.runtime.events import EventPublisher
from app.security.credentials import CredentialUnavailable, Keyring
from app.security.egress import EgressPolicy
from app.snapshot import AgentSnapshot, SnapshotModel
from app.store import ModelRow, Store

log = logging.getLogger(__name__)

DELTA_FLUSH_SECONDS = 0.05
CANCEL_POLL_SECONDS = 0.25
CONTINUE_PROMPT = "Continue exatamente de onde parou, sem repetir o que já escreveu."
MTOK = Decimal(1_000_000)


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
        provider_factory: ProviderFactory = make_provider,
        retry_base_delay: float = 1.0,
    ) -> None:
        self._store = store
        self._events = events
        self._redis = redis
        self._keyring = keyring
        self._egress = egress
        self._worker_id = worker_id
        self._lease = lease_seconds
        self._heartbeat = heartbeat_seconds
        self._provider_factory = provider_factory
        self._retry_base_delay = retry_base_delay

    # ------------------------------------------------------------ entrada

    async def execute(self, cmd: RunStartCommand, sec: SecurityContext) -> None:
        if cmd.task.kind != "conversation_message" or cmd.task.input_message_id is None:
            log.warning("tipo de tarefa não suportado", extra={"run_id": str(cmd.run_id)})
            return
        acquired = await self._store.acquire(sec, cmd.run_id, self._worker_id, self._lease)
        if acquired is None:
            # Já terminou, outro worker está com o lease, ou passou do prazo
            # (o dispatcher do Go marca timed_out).
            log.info("run não adquirido", extra={"run_id": str(cmd.run_id)})
            return
        conversation_id = acquired.conversation_id
        if conversation_id is None:
            return
        run = _RunContext(
            cmd=cmd,
            sec=sec,
            conversation_id=conversation_id,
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

        state: dict[str, Any] = {}
        if resumed:
            await self._store.fail_open_steps(sec, cmd.run_id, "worker_lost")
            state = await self._store.load_checkpoint(sec, cmd.run_id) or {}
        progress.committed = str(state.get("output", ""))

        if not state.get("done"):
            history = await self._store.conversation_history(
                sec,
                run.conversation_id,
                cmd.task.input_message_id,  # type: ignore[arg-type]
            )
            if not history or history[-1].id != cmd.task.input_message_id:
                raise ContextError("mensagem do usuário não encontrada")
            messages = [ChatMessage(role=Role(m.role), content=m.content) for m in history]
            await self._generate(run, agent, messages, progress, totals)

        message = await self._store.insert_assistant_message(
            sec,
            conversation_id=run.conversation_id,
            run_id=cmd.run_id,
            content=progress.text,
            correlation_id=run.correlation_id,
        )
        await self._emit(run, "message.completed", {"message": _message_json(message)})
        await self._finish(run, RunStatus.SUCCEEDED)

    async def _generate(
        self,
        run: _RunContext,
        agent: AgentSnapshot,
        history: list[ChatMessage],
        progress: Progress,
        totals: _Totals,
    ) -> None:
        primary = await self._target(run, agent.model)
        fallback = await self._target(run, agent.fallback_model) if agent.fallback_model else None
        caps = agent.model.capabilities
        max_out = min(agent.generation.max_output_tokens, caps.max_output_tokens)
        messages = context_builder.build(
            agent, history, context_window=caps.context_window, max_output_tokens=max_out
        )
        if progress.committed:  # retomada após um Step cortado por tamanho
            messages += [
                ChatMessage(role=Role.ASSISTANT, content=progress.committed),
                ChatMessage(role=Role.USER, content=CONTINUE_PROMPT),
            ]
        limits = run.cmd.limits
        continued = bool(progress.committed)
        iterations = 0
        while True:
            iterations += 1
            if iterations > limits.max_iterations:
                raise LimitExceeded("limite de iterações do agente atingido")
            await self._guard(run, primary)
            self._check_budget(primary, messages, max_out, limits, totals)

            step_id, seq = await self._store.start_step(
                run.sec, run.cmd.run_id, type="model_call", model=primary.row.name
            )
            try:
                text, finish, usage, used = await self._call(
                    run, primary, fallback, messages, agent, max_out, step_id, progress
                )
            except BaseException as exc:
                code = exc.code if isinstance(exc, EngineError) else "interrupted"
                await self._store.finish_step(run.sec, step_id, StepStatus.FAILED, error_code=code)
                raise
            await self._account(run, step_id, used, usage, totals)
            progress.committed += text
            progress.streaming = ""
            done = finish != FinishReason.LENGTH or continued
            await self._store.finish_step(
                run.sec,
                step_id,
                StepStatus.SUCCEEDED,
                checkpoint=(
                    run.cmd.run_id,
                    seq,
                    {"output": progress.committed, "done": done, "iterations": iterations},
                ),
            )
            if done:
                return
            continued = True
            messages += [
                ChatMessage(role=Role.ASSISTANT, content=text),
                ChatMessage(role=Role.USER, content=CONTINUE_PROMPT),
            ]

    async def _call(
        self,
        run: _RunContext,
        primary: _Target,
        fallback: _Target | None,
        messages: list[ChatMessage],
        agent: AgentSnapshot,
        max_out: int,
        step_id: UUID,
        progress: Progress,
    ) -> tuple[str, FinishReason, Usage, _Target]:
        try:
            text, finish, usage = await self._stream(
                run, primary, messages, agent, max_out, step_id, progress
            )
            return text, finish, usage, primary
        except ProviderUnavailable, ProviderRateLimited:
            # Fallback só antes de qualquer texto chegar ao cliente (spec, 8.2 e 8.3).
            if fallback is None or progress.streaming:
                raise
        await self._guard(run, fallback)
        text, finish, usage = await self._stream(
            run,
            fallback,
            messages,
            agent,
            min(max_out, fallback.snapshot.capabilities.max_output_tokens),
            step_id,
            progress,
        )
        return text, finish, usage, fallback

    async def _stream(
        self,
        run: _RunContext,
        target: _Target,
        messages: list[ChatMessage],
        agent: AgentSnapshot,
        max_out: int,
        step_id: UUID,
        progress: Progress,
    ) -> tuple[str, FinishReason, Usage]:
        row = target.row
        self._egress.check_url(row.base_url)
        request = ChatRequest(
            model=row.name,
            messages=messages,
            params=GenerationParams(
                temperature=agent.generation.temperature,
                top_p=agent.generation.top_p,
                max_output_tokens=max_out,
            ),
            timeout_seconds=float(row.timeout_seconds),
        )
        finish = FinishReason.STOP
        usage: Usage | None = None
        pending: list[str] = []
        last_flush = last_cancel_check = time.monotonic()
        async with self._egress.client(httpx.Timeout(row.timeout_seconds, connect=5)) as client:
            provider = self._provider_factory(
                ProviderConfig(
                    _provider_type(row), row.base_url, target.api_key, float(row.timeout_seconds)
                ),
                client,
            )
            async for chunk in stream_with_retry(
                provider, request, base_delay=self._retry_base_delay
            ):
                if chunk.delta_text:
                    progress.streaming += chunk.delta_text
                    pending.append(chunk.delta_text)
                if chunk.finish_reason:
                    finish = chunk.finish_reason
                if chunk.usage:
                    usage = chunk.usage
                now = time.monotonic()
                if pending and now - last_flush >= DELTA_FLUSH_SECONDS:
                    await self._emit(
                        run, "message.delta", {"text": "".join(pending), "step_id": str(step_id)}
                    )
                    pending.clear()
                    last_flush = now
                if now - last_cancel_check >= CANCEL_POLL_SECONDS:
                    last_cancel_check = now
                    await self._check_cancel(run)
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
        return text, finish, usage

    # ----------------------------------------------------------- políticas

    async def _guard(self, run: _RunContext, target: _Target) -> None:
        """Cancelamento e kill switches antes de cada chamada (spec, 13.2 e 13.4)."""
        await self._check_cancel(run)
        org_flag, agent_flag, provider_flag = await self._redis.mget(
            f"killswitch:org:{run.sec.organization_id}",
            f"killswitch:agent:{run.agent_id}",
            f"killswitch:provider:{target.row.provider_id}",
        )
        if org_flag or agent_flag:
            raise Cancelled("a execução foi bloqueada pelo administrador")
        if provider_flag:
            raise ProviderUnavailable("o provedor está desativado pelo administrador")

    async def _check_cancel(self, run: _RunContext) -> None:
        if await self._redis.exists(f"cancel:{run.cmd.run_id}"):
            raise Cancelled(SAFE_MESSAGES["cancelled"])

    def _check_budget(
        self,
        target: _Target,
        messages: list[ChatMessage],
        max_out: int,
        limits: Limits,
        totals: _Totals,
    ) -> None:
        """Estimativa antes de cada chamada (spec, 13.1); o saldo da organização vem na fatia 5."""
        est_in = sum(context_builder.message_tokens(m) for m in messages)
        if totals.input_tokens + totals.output_tokens + est_in + max_out > limits.max_total_tokens:
            raise LimitExceeded("limite de tokens da execução atingido")
        if totals.cost_usd + _cost(target.row, est_in, max_out) > limits.max_cost_usd:
            raise BudgetExceeded("limite de custo da execução atingido")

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
            msg = await self._store.insert_assistant_message(
                run.sec,
                conversation_id=run.conversation_id,
                run_id=run.cmd.run_id,
                content=progress.text,
                correlation_id=run.correlation_id,
            )
            await self._emit(run, "message.completed", {"message": _message_json(msg)})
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
    conversation_id: UUID
    correlation_id: str
    agent_id: UUID | None = None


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
