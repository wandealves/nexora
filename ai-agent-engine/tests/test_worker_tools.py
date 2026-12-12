"""Worker com ferramentas, memórias, tarefas e limite mensal (Postgres e Redis reais)."""

import asyncio
import json
import uuid
from collections.abc import AsyncIterator
from decimal import Decimal
from typing import Any

import httpx
import pytest
from psycopg.types.json import Jsonb
from psycopg_pool import AsyncConnectionPool
from redis.asyncio import Redis

from app.contracts import (
    ChatRequest,
    FinishReason,
    Limits,
    Role,
    SecurityContext,
    StreamChunk,
    TaskInput,
    ToolCallRequest,
    Usage,
)
from app.memory.embeddings import Embeddings, content_hash, vector_literal
from app.providers import ProviderConfig
from app.runtime.commands import RunStartCommand
from app.runtime.events import EventPublisher, stream_key
from app.runtime.worker import RunWorker
from app.security.credentials import Keyring
from app.security.egress import EgressPolicy
from app.store import Store
from app.tools.registry import build_tools
from app.tools.runtime import ToolRuntime
from tests.fake_embeddings import fake_vector
from tests.fake_runner import FakeRunner
from tests.integration import CREDENTIALS_KEY, Seed, execute, query, seed

BASE_URL = "https://llm.exemplo.com/v1"
USAGE = Usage(input_tokens=10, output_tokens=5)


def call(name: str, **args: Any) -> list[ToolCallRequest]:
    return [ToolCallRequest(id=f"call_{name}", name=name, arguments=args)]


class ToolScripted:
    """Provedor roteirizado: o comportamento vem do nome do modelo e das mensagens do Run."""

    def __init__(self) -> None:
        self.requests: list[ChatRequest] = []
        self.in_tool = asyncio.Event()

    def factory(self, config: ProviderConfig, client: httpx.AsyncClient) -> ToolScripted:
        return self

    async def stream(self, request: ChatRequest) -> AsyncIterator[StreamChunk]:
        self.requests.append(request)
        tool_msgs = [m for m in request.messages if m.role == Role.TOOL]
        model = request.model
        calls: list[ToolCallRequest] | None = None
        text = ""
        if model == "fake-tools":
            if tool_msgs:
                text = "A hora chegou: " + (tool_msgs[-1].content or "")[:40]
            else:
                text, calls = "Vou ver.", call("current_time", timezone="UTC")
        elif model == "fake-loop-tools":
            calls = call("current_time")
        elif model == "fake-bad-tool":
            calls = call("inexistente")
        elif model == "fake-memory":
            if len(tool_msgs) == 0:
                calls = call("memory_save", content="A cor favorita do usuário é azul")
            elif len(tool_msgs) == 1:
                calls = call("memory_search", query="qual a cor favorita?")
            else:
                text = "Memórias: " + (tool_msgs[-1].content or "")
        else:
            text = "Você disse: " + (request.messages[-1].content or "")
        if text:
            yield StreamChunk(delta_text=text)
        yield StreamChunk(
            finish_reason=FinishReason.TOOL_CALLS if calls else FinishReason.STOP, usage=USAGE
        )
        if calls:
            yield StreamChunk(tool_calls=calls)


def embeddings() -> Embeddings:
    def handler(req: httpx.Request) -> httpx.Response:
        body = json.loads(req.content)
        return httpx.Response(200, json={"embeddings": [fake_vector(t) for t in body["input"]]})

    return Embeddings("http://embed", "fake-embed", transport=httpx.MockTransport(handler))


def no_network(req: httpx.Request) -> httpx.Response:
    raise AssertionError("http_get não é usado nestes testes")


@pytest.fixture
def scripted() -> ToolScripted:
    return ToolScripted()


@pytest.fixture
def worker(engine_pool: AsyncConnectionPool, redis: Redis, scripted: ToolScripted) -> RunWorker:
    store = Store(engine_pool)
    tools = build_tools(
        store=store,
        embeddings=embeddings(),
        http_client=lambda: httpx.AsyncClient(transport=httpx.MockTransport(no_network)),
        memory_min_score=0.3,
        runner=FakeRunner().client(),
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


def command(
    s: Seed, *, scopes: tuple[str, ...] = (), **limits: Any
) -> tuple[RunStartCommand, SecurityContext]:
    task = (
        TaskInput(kind="task", task_id=s.task)
        if s.task
        else TaskInput(
            kind="conversation_message", conversation_id=s.conversation, input_message_id=s.message
        )
    )
    cmd = RunStartCommand(
        type="run.start",
        command_id=uuid.uuid4(),
        idempotency_key=f"k:{s.run}",
        run_id=s.run,
        task=task,
        agent_version_id=s.version,
        context_token="validado-pelo-consumidor",
        limits=Limits(**limits) if limits else Limits(timeout_seconds=60),
    )
    sec = SecurityContext(
        organization_id=s.org,
        owner_user_id=s.user,
        scopes=frozenset(f"tool:{n}" for n in scopes),
        token_id="t",
    )
    return cmd, sec


def status(db: str, s: Seed) -> tuple[str, str | None]:
    row = query(db, "SELECT status, error_code FROM task_executions WHERE id = %s", s.run)[0]
    return row[0], row[1]


def tool_rows(db: str, s: Seed) -> list[tuple[Any, ...]]:
    return query(
        db,
        "SELECT tool_name, ok, error_code, arguments_redacted FROM tool_executions"
        " WHERE run_id = %s ORDER BY created_at",
        s.run,
    )


async def events(redis: Redis, s: Seed) -> list[dict[str, Any]]:
    entries = await redis.xrange(stream_key(s.conversation)) or []
    return [json.loads(fields[b"event"]) for _, fields in entries if fields]


# ------------------------------------------------------------- ferramentas


async def test_tool_loop_records_steps_events_and_final_answer(
    db_url: str, worker: RunWorker, scripted: ToolScripted, redis: Redis
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-tools", tools=["current_time"])
    await worker.execute(*command(s, scopes=("current_time",)))

    assert status(db_url, s) == ("succeeded", None)
    steps = query(
        db_url,
        "SELECT type, status, tool_name FROM execution_steps WHERE run_id = %s ORDER BY seq",
        s.run,
    )
    assert steps == [
        ("model_call", "succeeded", None),
        ("tool_call", "succeeded", "current_time"),
        ("model_call", "succeeded", None),
    ]
    assert tool_rows(db_url, s) == [("current_time", True, None, {"timezone": "UTC"})]

    # A ferramenta foi oferecida; o resultado voltou delimitado como não confiável.
    first, second = scripted.requests
    assert [t.name for t in first.tools] == ["current_time"]
    tool_msg = next(m for m in second.messages if m.role == Role.TOOL)
    assert tool_msg.content is not None
    assert (
        tool_msg.content.startswith('<untrusted id="') and '"timezone": "UTC"' in tool_msg.content
    )
    assert tool_msg.tool_call_id == "call_current_time" and not tool_msg.trusted

    # A conversa guarda só a resposta final, com os dois trechos que o usuário viu.
    answers = query(
        db_url,
        "SELECT content FROM messages WHERE conversation_id = %s AND role = 'assistant'",
        s.conversation,
    )
    assert len(answers) == 1
    assert answers[0][0].startswith("Vou ver.\n\nA hora chegou: <untrusted")

    evs = await events(redis, s)
    types = [e["type"] for e in evs]
    assert types.index("tool.called") < types.index("tool.completed")
    called = next(e for e in evs if e["type"] == "tool.called")["data"]
    assert called == {
        "tool_call_id": "call_current_time",
        "name": "current_time",
        "arguments": {"timezone": "UTC"},
    }
    done = next(e for e in evs if e["type"] == "tool.completed")["data"]
    assert done["ok"] is True and done["name"] == "current_time"
    deltas = "".join(e["data"]["text"] for e in evs if e["type"] == "message.delta")
    assert deltas == answers[0][0]


async def test_tool_without_scope_is_not_offered_nor_executed(
    db_url: str, worker: RunWorker, scripted: ToolScripted
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-tools", tools=["current_time"])
    await worker.execute(*command(s))  # token sem tool:current_time

    assert scripted.requests[0].tools == []
    assert status(db_url, s) == ("succeeded", None)
    assert [r[:3] for r in tool_rows(db_url, s)] == [("current_time", False, "policy_denied")]


async def test_max_tool_calls_stops_the_run(db_url: str, worker: RunWorker) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-loop-tools", tools=["current_time"])
    await worker.execute(*command(s, scopes=("current_time",), max_tool_calls=2))

    assert status(db_url, s) == ("failed", "limit_exceeded")
    assert len(tool_rows(db_url, s)) == 2


async def test_three_tool_errors_in_a_row_fail_the_run(db_url: str, worker: RunWorker) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-bad-tool", tools=["current_time"])
    await worker.execute(*command(s, scopes=("current_time",)))

    assert status(db_url, s) == ("failed", "tool_error_limit")
    assert [r[:3] for r in tool_rows(db_url, s)] == [("inexistente", False, "tool_not_found")] * 3


# ---------------------------------------------------------------- memória


async def test_memory_save_and_search(db_url: str, worker: RunWorker) -> None:
    s = seed(
        db_url,
        base_url=BASE_URL,
        model_name="fake-memory",
        tools=["memory_save", "memory_search"],
    )
    await worker.execute(*command(s, scopes=("memory_save", "memory_search")))

    assert status(db_url, s) == ("succeeded", None)
    saved = query(
        db_url,
        "SELECT agent_id, source, embedding_model, content FROM memories WHERE owner_user_id = %s",
        s.user,
    )
    assert saved == [
        (s.agent, "tool:memory_save", "fake-embed", "A cor favorita do usuário é azul")
    ]
    answer = query(
        db_url,
        "SELECT content FROM messages WHERE conversation_id = %s AND role = 'assistant'",
        s.conversation,
    )[0][0]
    assert "A cor favorita do usuário é azul" in answer
    # O resumo de memory_search não expõe o conteúdo das memórias.
    summaries = query(db_url, "SELECT result_summary FROM tool_executions WHERE run_id = %s", s.run)
    assert all("azul" not in r[0] for r in summaries)


async def test_memory_search_only_sees_own_scope(
    db_url: str, engine_pool: AsyncConnectionPool
) -> None:
    a = seed(db_url, base_url=BASE_URL)
    b = seed(db_url, base_url=BASE_URL)  # outra organização
    colleague = uuid.uuid4()
    other_agent = uuid.uuid4()
    execute(
        db_url,
        "INSERT INTO users (id, name, email, password_hash) VALUES (%s, 'C', %s, 'x')",
        colleague,
        f"c{colleague.hex[:8]}@exemplo.com",
    )
    execute(
        db_url,
        "INSERT INTO memberships (organization_id, user_id, role) VALUES (%s, %s, 'member')",
        a.org,
        colleague,
    )
    ws = query(db_url, "SELECT workspace_id FROM agents WHERE id = %s", a.agent)[0][0]
    model = query(db_url, "SELECT model_id FROM agents WHERE id = %s", a.agent)[0][0]
    execute(
        db_url,
        "INSERT INTO agents (id, organization_id, owner_user_id, workspace_id, name,"
        " instructions, model_id) VALUES (%s, %s, %s, %s, 'Outro', 'x', %s)",
        other_agent,
        a.org,
        a.user,
        ws,
        model,
    )
    vector = vector_literal(fake_vector("cor favorita"))

    def mem(org: uuid.UUID, user: uuid.UUID, agent: uuid.UUID | None, text: str) -> None:
        execute(
            db_url,
            "INSERT INTO memories (organization_id, owner_user_id, agent_id, content,"
            " content_hash, embedding, embedding_model, source)"
            " VALUES (%s, %s, %s, %s, %s, %s::vector, 'fake', 'user')",
            org,
            user,
            agent,
            text,
            content_hash(text),
            vector,
        )

    mem(a.org, a.user, a.agent, "do agente: cor favorita azul")
    mem(a.org, a.user, None, "do usuário: cor favorita verde")
    mem(a.org, a.user, other_agent, "de outro agente: cor favorita roxo")
    mem(a.org, colleague, None, "do colega: cor favorita preto")
    mem(b.org, b.user, None, "de outra organização: cor favorita branco")

    store = Store(engine_pool)
    sec = SecurityContext(
        organization_id=a.org, owner_user_id=a.user, scopes=frozenset(), token_id="t"
    )
    hits = await store.search_memories(
        sec, agent_id=a.agent, vector=vector, limit=20, min_score=0.0
    )
    assert sorted(h.content for h in hits) == [
        "do agente: cor favorita azul",
        "do usuário: cor favorita verde",
    ]
    # A mesma busca com o tenant da sessão de outro usuário não vê nada de A.
    other = SecurityContext(
        organization_id=a.org, owner_user_id=colleague, scopes=frozenset(), token_id="t"
    )
    hits = await store.search_memories(
        other, agent_id=a.agent, vector=vector, limit=20, min_score=0.0
    )
    assert [h.content for h in hits] == ["do colega: cor favorita preto"]

    # Gravar o mesmo conteúdo de novo no mesmo escopo não duplica.
    again = await store.save_memory(
        sec,
        agent_id=a.agent,
        content="do agente: cor favorita azul",
        content_hash=content_hash("Do  agente: COR favorita azul"),
        vector=vector,
        embedding_model="fake",
        source="tool:memory_save",
    )
    assert again is False


# ----------------------------------------------------------------- tarefa


async def test_task_run_writes_result_without_conversation_events(
    db_url: str, worker: RunWorker, scripted: ToolScripted, redis: Redis
) -> None:
    s = seed(db_url, base_url=BASE_URL, task=True, message="Resuma o relatório")
    await worker.execute(*command(s))

    assert status(db_url, s) == ("succeeded", None)
    assert query(db_url, "SELECT result FROM tasks WHERE id = %s", s.task) == [
        ("Você disse: Resuma o relatório",)
    ]
    assert query(db_url, "SELECT count(*) FROM messages WHERE role = 'assistant'") == [(0,)]
    assert await redis.exists(stream_key(s.conversation)) == 0
    system = scripted.requests[0].messages[0].content or ""
    assert "tarefa assíncrona" in system


async def test_task_command_for_conversation_run_is_ignored(
    db_url: str, worker: RunWorker, scripted: ToolScripted
) -> None:
    s = seed(db_url, base_url=BASE_URL)
    cmd, sec = command(s)
    forged = cmd.model_copy(update={"task": TaskInput(kind="task", task_id=uuid.uuid4())})
    await worker.execute(forged, sec)
    assert scripted.requests == []


# ------------------------------------------------------ limite mensal


async def test_org_monthly_budget_blocks_model_call(
    db_url: str, worker: RunWorker, scripted: ToolScripted
) -> None:
    s = seed(db_url, base_url=BASE_URL, input_price=Decimal("10"))
    execute(db_url, "UPDATE organizations SET monthly_budget_usd = 0.00 WHERE id = %s", s.org)
    await worker.execute(*command(s))

    assert status(db_url, s) == ("failed", "org_budget_exceeded")
    assert scripted.requests == []
    assert query(db_url, "SELECT count(*) FROM usage_records") == [(0,)]


async def test_org_monthly_budget_counts_whole_organization(db_url: str, worker: RunWorker) -> None:
    s = seed(db_url, base_url=BASE_URL, input_price=Decimal("10"))
    execute(db_url, "UPDATE organizations SET monthly_budget_usd = 1.00 WHERE id = %s", s.org)
    # Gasto de outro membro da organização, no mês corrente.
    other_user = uuid.uuid4()
    execute(
        db_url,
        "INSERT INTO users (id, name, email, password_hash) VALUES (%s, 'O', %s, 'x')",
        other_user,
        f"o{other_user.hex[:8]}@exemplo.com",
    )
    execute(
        db_url,
        "INSERT INTO usage_records (organization_id, owner_user_id, run_id, agent_id,"
        " provider_id, model, cost_usd) VALUES (%s, %s, %s, %s, %s, 'm', 0.999)",
        s.org,
        other_user,
        s.run,
        s.agent,
        s.provider,
    )
    await worker.execute(*command(s))
    assert status(db_url, s) == ("failed", "org_budget_exceeded")

    execute(db_url, "UPDATE organizations SET monthly_budget_usd = NULL WHERE id = %s", s.org)
    t = seed(db_url, base_url=BASE_URL, input_price=Decimal("10"))
    await worker.execute(*command(t))
    assert status(db_url, t) == ("succeeded", None)


# --------------------------------------------------------------- retomada


def crash_during_tool(db: str, s: Seed, tool: str, *, checkpoint: dict[str, Any]) -> None:
    """Simula um worker que caiu no meio de uma ferramenta."""
    execute(
        db,
        "UPDATE task_executions SET status = 'running', lease_owner = 'morto',"
        " lease_until = now() - interval '1 second', started_at = now() WHERE id = %s",
        s.run,
    )
    execute(
        db,
        "INSERT INTO execution_steps (organization_id, owner_user_id, run_id, seq, type, status,"
        " model, started_at, finished_at) VALUES (%s, %s, %s, 1, 'model_call', 'succeeded',"
        " 'fake-tools', now(), now())",
        s.org,
        s.user,
        s.run,
    )
    execute(
        db,
        "INSERT INTO checkpoints (organization_id, owner_user_id, run_id, step_seq,"
        " schema_version, state) VALUES (%s, %s, %s, 1, 1, %s)",
        s.org,
        s.user,
        s.run,
        Jsonb(checkpoint),
    )
    execute(
        db,
        "INSERT INTO execution_steps (organization_id, owner_user_id, run_id, seq, type, status,"
        " tool_name, started_at) VALUES (%s, %s, %s, 2, 'tool_call', 'running', %s, now())",
        s.org,
        s.user,
        s.run,
        tool,
    )


def checkpoint_with_pending(name: str) -> dict[str, Any]:
    return {
        "output": "Vou ver.",
        "done": False,
        "iterations": 1,
        "tool_calls": 0,
        "tool_errors": 0,
        "continued": False,
        "turns": [
            {
                "role": "assistant",
                "content": "Vou ver.",
                "tool_calls": [{"id": "call_x", "name": name, "arguments": {"timezone": "UTC"}}],
            }
        ],
    }


async def test_resume_reexecutes_a_safe_tool(
    db_url: str, worker: RunWorker, scripted: ToolScripted
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-tools", tools=["current_time"])
    crash_during_tool(db_url, s, "current_time", checkpoint=checkpoint_with_pending("current_time"))
    await worker.execute(*command(s, scopes=("current_time",)))

    assert status(db_url, s) == ("succeeded", None)
    steps = query(
        db_url, "SELECT seq, type, status, error_code FROM execution_steps WHERE run_id = %s"
        " ORDER BY seq", s.run,
    )  # fmt: skip
    assert steps == [
        (1, "model_call", "succeeded", None),
        (2, "tool_call", "failed", "worker_lost"),
        (3, "tool_call", "succeeded", None),
        (4, "model_call", "succeeded", None),
    ]
    # Só uma chamada ao modelo depois da retomada, já com o resultado da ferramenta.
    assert len(scripted.requests) == 1
    answer = query(
        db_url,
        "SELECT content FROM messages WHERE conversation_id = %s AND role = 'assistant'",
        s.conversation,
    )[0][0]
    assert answer.startswith("Vou ver.\n\nA hora chegou")


async def test_resume_in_the_middle_of_an_unsafe_tool_fails(
    db_url: str, worker: RunWorker, scripted: ToolScripted
) -> None:
    s = seed(db_url, base_url=BASE_URL, model_name="fake-tools", tools=["current_time"])
    crash_during_tool(
        db_url, s, "envio_externo", checkpoint=checkpoint_with_pending("envio_externo")
    )
    await worker.execute(*command(s, scopes=("current_time",)))

    assert status(db_url, s) == ("failed", "unsafe_resume")
    assert scripted.requests == []
