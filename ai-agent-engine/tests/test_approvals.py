"""Approval Center no worker: pausa, retomada, recusa e vencimento (Postgres e Redis reais).

O lado do Go (decidir e devolver o Run à fila) é simulado com SQL, igual ao
que approvals.Decide faz numa transação.
"""

from collections.abc import AsyncIterator
from typing import Any

import httpx
import pytest
from psycopg_pool import AsyncConnectionPool
from redis.asyncio import Redis

from app.contracts import ChatRequest, FinishReason, Role, StreamChunk, ToolCallRequest
from app.providers import ProviderConfig
from app.runtime.events import EventPublisher
from app.runtime.worker import RunWorker
from app.security.credentials import Keyring
from app.security.egress import EgressPolicy
from app.store import Store
from app.tools.registry import build_tools
from app.tools.runtime import ToolRuntime
from tests.fake_runner import FakeRunner
from tests.integration import CREDENTIALS_KEY, Seed, execute, query, seed
from tests.test_worker_tools import (
    BASE_URL,
    USAGE,
    command,
    embeddings,
    events,
    no_network,
    status,
    tool_rows,
)

WRITE = {"path": "notas.md", "content": "um\ndois\n"}


class Scripted:
    """Pede uma ferramenta (do nome do modelo) e depois responde com o resultado."""

    def __init__(self) -> None:
        self.requests: list[ChatRequest] = []

    def factory(self, config: ProviderConfig, client: httpx.AsyncClient) -> Scripted:
        return self

    async def stream(self, request: ChatRequest) -> AsyncIterator[StreamChunk]:
        self.requests.append(request)
        tool_msgs = [m for m in request.messages if m.role == Role.TOOL]
        calls: list[ToolCallRequest] | None = None
        text = ""
        if tool_msgs:
            text = "Resultado: " + (tool_msgs[-1].content or "")
        elif request.model == "fake-write":
            calls = [ToolCallRequest(id="call_w", name="fs_write", arguments=WRITE)]
        elif request.model == "fake-delete":
            calls = [ToolCallRequest(id="call_d", name="fs_delete", arguments={"path": "a.md"})]
        if text:
            yield StreamChunk(delta_text=text)
        yield StreamChunk(
            finish_reason=FinishReason.TOOL_CALLS if calls else FinishReason.STOP, usage=USAGE
        )
        if calls:
            yield StreamChunk(tool_calls=calls)


@pytest.fixture
def runner() -> FakeRunner:
    return FakeRunner()


@pytest.fixture
def scripted() -> Scripted:
    return Scripted()


@pytest.fixture
def worker(
    engine_pool: AsyncConnectionPool, redis: Redis, scripted: Scripted, runner: FakeRunner
) -> RunWorker:
    store = Store(engine_pool)
    tools = build_tools(
        store=store,
        embeddings=embeddings(),
        http_client=lambda: httpx.AsyncClient(transport=httpx.MockTransport(no_network)),
        memory_min_score=0.3,
        runner=runner.client(),
    )
    return RunWorker(
        store=store,
        events=EventPublisher(redis, maxlen=1000, ttl_seconds=600),
        redis=redis,
        keyring=Keyring({"c1": CREDENTIALS_KEY}),
        egress=EgressPolicy([]),
        worker_id="w-test",
        lease_seconds=30,
        heartbeat_seconds=0.2,
        tools=ToolRuntime(tools, redis),
        provider_factory=scripted.factory,
        retry_base_delay=0.01,
        tool_poll_seconds=0.05,
    )


def approval(db: str, s: Seed) -> tuple[Any, ...]:
    return query(
        db,
        "SELECT status, tool_name, risk, arguments_preview, payload_hash, conversation_id"
        " FROM approvals WHERE run_id = %s",
        s.run,
    )[0]


def decide(db: str, s: Seed, decision: str, reason: str | None = None) -> None:
    """O que o Go faz ao decidir: grava a decisão e devolve o Run à fila."""
    execute(
        db,
        "UPDATE approvals SET status = %s, reason = %s, decided_at = now() WHERE run_id = %s",
        decision,
        reason,
        s.run,
    )
    execute(
        db,
        "UPDATE task_executions SET status = 'queued', waiting_since = NULL WHERE id = %s",
        s.run,
    )


def writes(runner: FakeRunner) -> list[str]:
    return [rest for method, rest, _ in runner.calls if method == "PUT"]


async def test_write_pauses_then_runs_once_after_approval(
    db_url: str, worker: RunWorker, runner: FakeRunner, scripted: Scripted, redis: Redis
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-write", tools=["fs_write"])
    cmd, sec = command(s, scopes=("fs_write",))
    await worker.execute(cmd, sec)

    # Parou antes de agir: nada escrito, Run sem dono, pedido com o conteúdo.
    assert status(db_url, s) == ("waiting_for_approval", None)
    lease = query(
        db_url,
        "SELECT lease_owner, waiting_since IS NOT NULL FROM task_executions WHERE id = %s",
        s.run,
    )
    assert lease == [(None, True)]
    st, tool, risk, preview, digest, conv = approval(db_url, s)
    assert (st, tool, risk, preview, conv) == (
        "pending",
        "fs_write",
        "write",
        WRITE,
        s.conversation,
    )
    assert len(digest) == 64
    assert writes(runner) == []
    evs = await events(redis, s)
    requested = next(e for e in evs if e["type"] == "approval.requested")["data"]
    assert requested["name"] == "fs_write" and requested["arguments"] == WRITE
    assert {"status": "waiting_for_approval"} in [
        e["data"] for e in evs if e["type"] == "run.status_changed"
    ]

    # Um comando repetido enquanto espera não faz nada.
    await worker.execute(cmd, sec)
    assert status(db_url, s) == ("waiting_for_approval", None)

    decide(db_url, s, "approved")
    await worker.execute(cmd, sec)
    assert status(db_url, s) == ("succeeded", None)
    assert writes(runner) == ["files/content"]
    assert runner.ws(s.org, s.agent)["notas.md"] == b"um\ndois\n"
    # O modelo foi chamado duas vezes no total: antes da pausa e depois da ferramenta.
    assert len(scripted.requests) == 2
    rows = tool_rows(db_url, s)
    assert [r[:3] for r in rows] == [("fs_write", True, None)]
    # A auditoria guarda o tamanho, não o conteúdo.
    assert rows[0][3] == {"path": "notas.md", "content": "[8 caracteres]"}
    answer = query(
        db_url,
        "SELECT content FROM messages WHERE conversation_id = %s AND role = 'assistant'",
        s.conversation,
    )[0][0]
    assert "Arquivo criado: notas.md" in answer


async def test_rejection_goes_back_to_the_model(
    db_url: str, worker: RunWorker, runner: FakeRunner, scripted: Scripted
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-write", tools=["fs_write"])
    cmd, sec = command(s, scopes=("fs_write",))
    await worker.execute(cmd, sec)
    decide(db_url, s, "rejected", "não mexa nas notas")
    await worker.execute(cmd, sec)

    assert status(db_url, s) == ("succeeded", None)
    assert writes(runner) == []
    assert [r[:3] for r in tool_rows(db_url, s)] == [("fs_write", False, "rejected")]
    last = scripted.requests[-1]
    tool_msg = next(m for m in last.messages if m.role == Role.TOOL)
    assert "recusou" in (tool_msg.content or "") and "não mexa nas notas" in (
        tool_msg.content or ""
    )


async def test_changed_payload_is_not_executed(
    db_url: str, worker: RunWorker, runner: FakeRunner
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-write", tools=["fs_write"])
    cmd, sec = command(s, scopes=("fs_write",))
    await worker.execute(cmd, sec)
    decide(db_url, s, "approved")
    # Aprovação de outro payload (como se os argumentos tivessem mudado).
    execute(db_url, "UPDATE approvals SET payload_hash = %s WHERE run_id = %s", "0" * 64, s.run)
    await worker.execute(cmd, sec)

    assert writes(runner) == []
    assert [r[:3] for r in tool_rows(db_url, s)] == [("fs_write", False, "rejected")]


async def test_expired_approval_fails_the_run(
    db_url: str, worker: RunWorker, runner: FakeRunner
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-write", tools=["fs_write"])
    cmd, sec = command(s, scopes=("fs_write",))
    await worker.execute(cmd, sec)
    decide(db_url, s, "expired")
    await worker.execute(cmd, sec)

    assert status(db_url, s) == ("failed", "approval_expired")
    assert writes(runner) == []


async def test_autonomy_decides_what_needs_approval(
    db_url: str, worker: RunWorker, runner: FakeRunner
) -> None:
    # controlled_autonomous: escrever é automático...
    s = seed(
        db_url,
        base_url=BASE_URL,
        model_name="fake-write",
        tools=["fs_write"],
        autonomy="controlled_autonomous",
    )
    await worker.execute(*command(s, scopes=("fs_write",)))
    assert status(db_url, s) == ("succeeded", None)
    assert writes(runner) == ["files/content"]
    assert query(db_url, "SELECT count(*) FROM approvals WHERE run_id = %s", s.run) == [(0,)]

    # ...mas apagar ainda pede aprovação.
    d = seed(
        db_url,
        base_url=BASE_URL,
        model_name="fake-delete",
        tools=["fs_delete"],
        autonomy="controlled_autonomous",
    )
    await worker.execute(*command(d, scopes=("fs_delete",)))
    assert status(db_url, d) == ("waiting_for_approval", None)
    assert approval(db_url, d)[:3] == ("pending", "fs_delete", "destructive")

    # proactive: apagar é automático.
    p = seed(
        db_url,
        base_url=BASE_URL,
        model_name="fake-delete",
        tools=["fs_delete"],
        autonomy="proactive",
    )
    runner.ws(p.org, p.agent)["a.md"] = b"x"
    await worker.execute(*command(p, scopes=("fs_delete",)))
    assert status(db_url, p) == ("succeeded", None)
    assert "a.md" not in runner.ws(p.org, p.agent)


async def test_approval_is_isolated_by_tenant(db_url: str, worker: RunWorker) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-write", tools=["fs_write"])
    other = seed(db_url, base_url=BASE_URL)
    await worker.execute(*command(s, scopes=("fs_write",)))
    # Outra organização não vê o pedido, nem pela role do engine.
    _, other_sec = command(other)
    store = worker._store
    assert await store.get_approval(other_sec, s.run, "call_w") is None
    _, sec = command(s)
    row = await store.get_approval(sec, s.run, "call_w")
    assert row is not None and row.status == "pending"
