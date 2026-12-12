"""Worker contra Postgres e Redis reais, com um provedor roteirizado em memória."""

import asyncio
import json
import uuid
from collections.abc import AsyncIterator
from decimal import Decimal
from typing import Any

import httpx
import pytest
from psycopg_pool import AsyncConnectionPool
from redis.asyncio import Redis

from app.contracts import (
    ChatRequest,
    FinishReason,
    Limits,
    ProviderAuthError,
    ProviderUnavailable,
    SecurityContext,
    StreamChunk,
    TaskInput,
    Usage,
)
from app.providers import ProviderConfig
from app.runtime.commands import RunStartCommand
from app.runtime.events import EventPublisher, stream_key
from app.runtime.worker import CONTINUE_PROMPT, RunWorker
from app.security.credentials import Keyring
from app.security.egress import EgressPolicy
from app.store import Store
from tests.integration import CREDENTIALS_KEY, Seed, execute, query, seed

BASE_URL = "https://llm.exemplo.com/v1"


class Scripted:
    """Provedor em memória; o comportamento vem do nome do modelo."""

    def __init__(self) -> None:
        self.requests: list[ChatRequest] = []
        self.configs: list[ProviderConfig] = []
        self.started = asyncio.Event()

    def factory(self, config: ProviderConfig, client: httpx.AsyncClient) -> Scripted:
        self.configs.append(config)
        return self

    async def stream(self, request: ChatRequest) -> AsyncIterator[StreamChunk]:
        self.requests.append(request)
        model = request.model
        last = request.messages[-1].content or ""
        if model == "fake-500":
            raise ProviderUnavailable("caiu")
        if model == "fake-auth":
            raise ProviderAuthError("chave recusada")
        if model == "fake-length":
            if last == CONTINUE_PROMPT:
                yield StreamChunk(
                    delta_text="fim.",
                    finish_reason=FinishReason.STOP,
                    usage=Usage(input_tokens=5, output_tokens=1),
                )
            else:
                yield StreamChunk(
                    delta_text="Começo ",
                    finish_reason=FinishReason.LENGTH,
                    usage=Usage(input_tokens=5, output_tokens=2),
                )
            return
        parts = ["Você ", "disse: ", last]
        if model == "fake-slow":
            parts = [f"parte{i} " for i in range(30)]
        for part in parts:
            yield StreamChunk(delta_text=part)
            self.started.set()
            await asyncio.sleep(0.1 if model == "fake-slow" else 0)
        yield StreamChunk(
            finish_reason=FinishReason.STOP, usage=Usage(input_tokens=10, output_tokens=5)
        )


@pytest.fixture
def scripted() -> Scripted:
    return Scripted()


@pytest.fixture
def worker(engine_pool: AsyncConnectionPool, redis: Redis, scripted: Scripted) -> RunWorker:
    return RunWorker(
        store=Store(engine_pool),
        events=EventPublisher(redis, maxlen=1000, ttl_seconds=600),
        redis=redis,
        keyring=Keyring({"c1": CREDENTIALS_KEY}),
        egress=EgressPolicy([]),
        worker_id="w-test",
        lease_seconds=30,
        heartbeat_seconds=0.2,
        provider_factory=scripted.factory,
        retry_base_delay=0.01,
    )


def command(s: Seed, **limits: Any) -> tuple[RunStartCommand, SecurityContext]:
    cmd = RunStartCommand(
        type="run.start",
        command_id=uuid.uuid4(),
        idempotency_key=f"msg:{s.message}",
        run_id=s.run,
        task=TaskInput(
            kind="conversation_message", conversation_id=s.conversation, input_message_id=s.message
        ),
        agent_version_id=s.version,
        context_token="validado-pelo-consumidor",
        limits=Limits(**limits) if limits else Limits(timeout_seconds=60),
    )
    sec = SecurityContext(
        organization_id=s.org, owner_user_id=s.user, scopes=frozenset(), token_id="t"
    )
    return cmd, sec


def run_row(db: str, s: Seed) -> dict[str, Any]:
    cols = [
        "status",
        "error_code",
        "resume_count",
        "input_tokens",
        "output_tokens",
        "cost_usd",
        "lease_owner",
    ]
    row = query(db, f"SELECT {', '.join(cols)} FROM task_executions WHERE id = %s", s.run)[0]
    return dict(zip(cols, row, strict=True))


def assistant_messages(db: str, s: Seed) -> list[str]:
    rows = query(
        db,
        "SELECT content FROM messages WHERE conversation_id = %s"
        " AND role = 'assistant' ORDER BY id",
        s.conversation,
    )
    return [r[0] for r in rows]


async def events(redis: Redis, s: Seed) -> list[dict[str, Any]]:
    entries = await redis.xrange(stream_key(s.conversation)) or []
    return [json.loads(fields[b"event"]) for _, fields in entries if fields]


# ----------------------------------------------------------------- jornada


async def test_conversation_run_succeeds(
    db_url: str, worker: RunWorker, scripted: Scripted, redis: Redis
) -> None:
    s = seed(
        db_url,
        base_url=BASE_URL,
        api_key="sk-real",
        input_price=Decimal("2"),
        history=[("user", "Primeira"), ("assistant", "Resposta")],
    )
    await worker.execute(*command(s))

    run = run_row(db_url, s)
    assert run["status"] == "succeeded" and run["lease_owner"] is None
    assert (run["input_tokens"], run["output_tokens"]) == (10, 5)
    assert run["cost_usd"] == Decimal("0.000030")  # 15 tokens a US$ 2/Mtok
    assert assistant_messages(db_url, s) == ["Resposta", "Você disse: Olá"]

    # O modelo recebeu instruções, histórico e a mensagem atual; a chave decifrada.
    req = scripted.requests[0]
    assert [m.role.value for m in req.messages] == ["system", "user", "assistant", "user"]
    assert "Responda com educação." in (req.messages[0].content or "")
    assert scripted.configs[0].api_key == "sk-real"

    steps = query(db_url, "SELECT type, status FROM execution_steps WHERE run_id = %s", s.run)
    assert steps == [("model_call", "succeeded")]
    assert query(db_url, "SELECT count(*) FROM checkpoints WHERE run_id = %s", s.run) == [(1,)]
    assert query(
        db_url,
        "SELECT model, input_tokens, output_tokens, estimated FROM usage_records WHERE run_id = %s",
        s.run,
    ) == [("fake-echo", 10, 5, False)]
    actions = [r[0] for r in query(db_url, "SELECT action FROM audit_logs ORDER BY id")]
    assert actions == ["credential.decrypt", "run.succeeded"]
    leaked = query(
        db_url, "SELECT count(*) FROM audit_logs WHERE metadata::text LIKE %s", "%sk-real%"
    )
    assert leaked == [(0,)]

    evs = await events(redis, s)
    types = [e["type"] for e in evs]
    assert types[0] == "run.status_changed" and evs[0]["data"] == {"status": "running"}
    assert types[-3:] == ["usage.recorded", "message.completed", "run.status_changed"]
    assert evs[-1]["data"] == {"status": "succeeded"}
    assert (
        "".join(e["data"]["text"] for e in evs if e["type"] == "message.delta") == "Você disse: Olá"
    )
    assert [e["seq"] for e in evs] == sorted(e["seq"] for e in evs)
    assert "sk-real" not in json.dumps(evs)


async def test_run_of_another_tenant_is_invisible(
    db_url: str, worker: RunWorker, scripted: Scripted
) -> None:
    s = seed(db_url, base_url=BASE_URL)
    other = seed(db_url, base_url=BASE_URL)
    cmd, _ = command(s)
    for org, user in [(other.org, other.user), (s.org, other.user), (other.org, s.user)]:
        sec = SecurityContext(
            organization_id=org, owner_user_id=user, scopes=frozenset(), token_id="t"
        )
        await worker.execute(cmd, sec)
    assert run_row(db_url, s)["status"] == "queued"
    assert scripted.requests == []


async def test_run_already_finished_is_not_executed(
    db_url: str, worker: RunWorker, scripted: Scripted
) -> None:
    s = seed(db_url, base_url=BASE_URL)
    query(
        db_url, "UPDATE task_executions SET status = 'cancelled' WHERE id = %s RETURNING id", s.run
    )
    await worker.execute(*command(s))
    assert run_row(db_url, s)["status"] == "cancelled"
    assert scripted.requests == []


# ----------------------------------------------------- interrupções e limites


async def test_cancel_during_streaming_keeps_partial_answer(
    db_url: str, worker: RunWorker, scripted: Scripted, redis: Redis
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-slow")
    task = asyncio.create_task(worker.execute(*command(s)))
    await asyncio.wait_for(scripted.started.wait(), 5)
    await redis.set(f"cancel:{s.run}", "1", ex=60)
    await asyncio.wait_for(task, 10)

    run = run_row(db_url, s)
    assert run["status"] == "cancelled" and run["error_code"] == "cancelled"
    partial = assistant_messages(db_url, s)
    assert len(partial) == 1 and partial[0].startswith("parte0 ") and "parte29" not in partial[0]
    assert query(
        db_url, "SELECT status, error_code FROM execution_steps WHERE run_id = %s", s.run
    ) == [("failed", "cancelled")]


async def test_deadline_times_out(db_url: str, worker: RunWorker) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-slow", deadline_seconds=1)
    await asyncio.wait_for(worker.execute(*command(s)), 10)
    assert run_row(db_url, s)["status"] == "timed_out"


async def test_length_asks_for_continuation_once(db_url: str, worker: RunWorker) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-length")
    await worker.execute(*command(s))
    assert run_row(db_url, s)["status"] == "succeeded"
    assert assistant_messages(db_url, s) == ["Começo fim."]
    assert query(db_url, "SELECT count(*) FROM execution_steps WHERE run_id = %s", s.run) == [(2,)]


async def test_fallback_model_when_primary_is_unavailable(
    db_url: str, worker: RunWorker, scripted: Scripted
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-500", fallback_name="fake-echo")
    await worker.execute(*command(s))
    assert run_row(db_url, s)["status"] == "succeeded"
    assert [r.model for r in scripted.requests] == ["fake-500"] * 3 + ["fake-echo"]
    assert query(db_url, "SELECT model FROM usage_records WHERE run_id = %s", s.run) == [
        ("fake-echo",)
    ]


async def test_non_retryable_provider_error_fails_run(
    db_url: str, worker: RunWorker, scripted: Scripted, redis: Redis
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-auth")
    await worker.execute(*command(s))
    run = run_row(db_url, s)
    assert (run["status"], run["error_code"]) == ("failed", "provider_auth_failed")
    assert len(scripted.requests) == 1
    errors = [e for e in await events(redis, s) if e["type"] == "run.error"]
    assert errors[0]["data"]["code"] == "provider_auth_failed"
    assert errors[0]["data"]["retryable"] is False


async def test_cost_limit_is_checked_before_calling(
    db_url: str, worker: RunWorker, scripted: Scripted
) -> None:
    s = seed(db_url, base_url=BASE_URL, input_price=Decimal("1000"))
    await worker.execute(*command(s, max_cost_usd=Decimal("0.01")))
    run = run_row(db_url, s)
    assert (run["status"], run["error_code"]) == ("failed", "budget_exceeded")
    assert scripted.requests == []


async def test_killswitch_of_org_stops_run(
    db_url: str, worker: RunWorker, scripted: Scripted, redis: Redis
) -> None:
    s = seed(db_url, base_url=BASE_URL)
    await redis.set(f"killswitch:org:{s.org}", "1", ex=60)
    try:
        await worker.execute(*command(s))
    finally:
        await redis.delete(f"killswitch:org:{s.org}")
    assert run_row(db_url, s)["status"] == "cancelled"
    assert scripted.requests == []


async def test_unknown_snapshot_schema_fails(db_url: str, worker: RunWorker) -> None:
    s = seed(db_url, base_url=BASE_URL)
    execute(db_url, "ALTER TABLE agent_versions DISABLE TRIGGER USER")
    query(
        db_url,
        "UPDATE agent_versions SET snapshot = snapshot || '{\"schema_version\": 99}'"
        " WHERE id = %s RETURNING id",
        s.version,
    )
    await worker.execute(*command(s))
    assert run_row(db_url, s)["error_code"] == "unsupported_snapshot"


# -------------------------------------------------------------- retomada


async def test_resume_after_worker_died_mid_model_call(
    db_url: str, worker: RunWorker, scripted: Scripted
) -> None:
    s = seed(db_url, base_url=BASE_URL)
    # Outro worker começou, abriu um Step e morreu: lease vencido.
    query(
        db_url,
        "UPDATE task_executions SET status = 'running', lease_owner = 'morto',"
        " lease_until = now() - interval '1 second', started_at = now()"
        " WHERE id = %s RETURNING id",
        s.run,
    )
    query(
        db_url,
        "INSERT INTO execution_steps (organization_id, owner_user_id, run_id, seq,"
        " type, status) VALUES (%s, %s, %s, 1, 'model_call', 'running') RETURNING id",
        s.org,
        s.user,
        s.run,
    )
    await worker.execute(*command(s))

    run = run_row(db_url, s)
    assert (run["status"], run["resume_count"]) == ("succeeded", 1)
    steps = query(
        db_url,
        "SELECT seq, status, error_code FROM execution_steps WHERE run_id = %s ORDER BY seq",
        s.run,
    )
    assert steps == [(1, "failed", "worker_lost"), (2, "succeeded", None)]
    assert assistant_messages(db_url, s) == ["Você disse: Olá"]


async def test_resume_after_answer_was_generated_does_not_call_model_again(
    db_url: str, worker: RunWorker, scripted: Scripted
) -> None:
    s = seed(db_url, base_url=BASE_URL)
    query(
        db_url,
        "UPDATE task_executions SET status = 'running', lease_owner = 'morto',"
        " lease_until = now() - interval '1 second' WHERE id = %s RETURNING id",
        s.run,
    )
    query(
        db_url,
        "INSERT INTO checkpoints (organization_id, owner_user_id, run_id, step_seq,"
        " schema_version, state) VALUES (%s, %s, %s, 1, 1,"
        ' \'{"output": "já gerado", "done": true}\') RETURNING run_id',
        s.org,
        s.user,
        s.run,
    )
    await worker.execute(*command(s))
    assert run_row(db_url, s)["status"] == "succeeded"
    assert assistant_messages(db_url, s) == ["já gerado"]
    assert scripted.requests == []


async def test_live_lease_is_not_stolen(db_url: str, worker: RunWorker, scripted: Scripted) -> None:
    s = seed(db_url, base_url=BASE_URL)
    query(
        db_url,
        "UPDATE task_executions SET status = 'running', lease_owner = 'vivo',"
        " lease_until = now() + interval '30 seconds' WHERE id = %s RETURNING id",
        s.run,
    )
    await worker.execute(*command(s))
    assert run_row(db_url, s)["lease_owner"] == "vivo"
    assert scripted.requests == []


async def test_resume_limit_is_respected(
    db_url: str, worker: RunWorker, scripted: Scripted
) -> None:
    s = seed(db_url, base_url=BASE_URL)
    query(
        db_url,
        "UPDATE task_executions SET status = 'running', lease_owner = 'morto',"
        " resume_count = 2, lease_until = now() - interval '1 second'"
        " WHERE id = %s RETURNING id",
        s.run,
    )
    await worker.execute(*command(s))
    assert run_row(db_url, s)["status"] == "running"  # o dispatcher do Go marca 'failed'
    assert scripted.requests == []


async def test_command_dedup(engine_pool: AsyncConnectionPool) -> None:
    store = Store(engine_pool)
    cid = uuid.uuid4()
    assert await store.mark_command(cid) is True
    assert await store.mark_command(cid) is False
