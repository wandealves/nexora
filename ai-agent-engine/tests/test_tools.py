"""Ferramentas internas, runtime de autorização e execução, circuit breaker e orçamento."""

import asyncio
import json
import re
import socket
import uuid
from decimal import Decimal
from pathlib import Path
from typing import Any

import httpx
import pytest
from redis.asyncio import Redis

from app.contracts import (
    Cancelled,
    OrgBudgetExceeded,
    ProviderUnavailable,
    RiskLevel,
    SecurityContext,
    ToolCallRequest,
    ToolDefinition,
    ToolValidationError,
)
from app.providers.circuit import CircuitBreaker
from app.runtime.budget import OrgBudget
from app.snapshot import AgentSnapshot
from app.tools import http_get as http_get_module
from app.tools.base import Tool, ToolContext, ToolOutput, redact_url
from app.tools.http_get import check_target, domain_allowed, html_to_text, make_http_get
from app.tools.registry import DEFINITIONS, current_time
from app.tools.runtime import ToolRuntime, killswitch_key, scope

CATALOG = Path(__file__).resolve().parents[2] / "ai-platform-api/internal/modules/agents/catalog.go"


def sec(*tools: str) -> SecurityContext:
    return SecurityContext(
        organization_id=uuid.uuid4(),
        owner_user_id=uuid.uuid4(),
        scopes=frozenset(scope(t) for t in tools),
        token_id="t",
    )


def ctx(security: SecurityContext, **config: Any) -> ToolContext:
    return ToolContext(
        sec=security,
        run_id=uuid.uuid4(),
        agent_id=uuid.uuid4(),
        conversation_id=uuid.uuid4(),
        task_id=None,
        config=config,
    )


def agent(*tools: str | tuple[str, dict[str, Any]]) -> AgentSnapshot:
    items = []
    for t in tools:
        name, config = (t, {}) if isinstance(t, str) else t
        items.append({"name": name, "version": "1", "risk": "read", "config": config})
    model = {
        "id": str(uuid.uuid4()),
        "provider_id": str(uuid.uuid4()),
        "name": "m",
        "capabilities": {
            "context_window": 8000,
            "max_output_tokens": 512,
            "supports_tools": True,
            "supports_streaming": True,
        },
    }
    return AgentSnapshot.parse(
        {
            "schema_version": 1,
            "agent_id": str(uuid.uuid4()),
            "version": 1,
            "name": "A",
            "instructions": "x",
            "autonomy_level": "assistant",
            "model": model,
            "generation": {"max_output_tokens": 512},
            "limits": {
                "max_iterations": 10,
                "max_tool_calls": 20,
                "max_total_tokens": 200000,
                "max_cost_usd": "0.50",
                "timeout_seconds": 60,
            },
            "tools": items,
        }
    )


# ------------------------------------------------------------- catálogo


def test_definitions_match_go_catalog() -> None:
    source = CATALOG.read_text()
    found = re.findall(
        r'Name: "(\w+)", Version: "(\w+)", Risk: gen\.ToolRisk(\w+), Idempotent: (true|false)',
        source,
    )
    assert {n for n, *_ in found} == set(DEFINITIONS)
    for name, version, risk, idempotent in found:
        d = DEFINITIONS[name]
        assert d.version == version
        assert d.risk == RiskLevel(risk.lower())
        assert d.idempotent == (idempotent == "true")
        # As propriedades do schema também batem.
        block = source[source.index(f'"{name}": {{') :]
        block = block[: block.index("\n\t},")]
        props = set(re.findall(r'"(\w+)":\s+map\[string\]any\{"type"', block))
        assert props == set(d.input_schema["properties"]), name


# ---------------------------------------------------------- current_time


async def test_current_time_uses_timezone() -> None:
    out = await current_time({"timezone": "America/Sao_Paulo"}, ctx(sec()))
    data = json.loads(out.content)
    assert data["timezone"] == "America/Sao_Paulo"
    assert data["datetime"].endswith("-03:00")
    assert data["weekday"].endswith("-feira") or data["weekday"] in ("sábado", "domingo")


@pytest.mark.parametrize("tz", ["Marte/Olympus", "../../etc/passwd", ""])
async def test_current_time_rejects_unknown_timezone(tz: str) -> None:
    if not tz:
        out = await current_time({"timezone": tz}, ctx(sec()))
        assert json.loads(out.content)["timezone"] == "UTC"
        return
    with pytest.raises(ToolValidationError):
        await current_time({"timezone": tz}, ctx(sec()))


# --------------------------------------------------------------- http_get


@pytest.mark.parametrize(
    ("host", "allowed", "ok"),
    [
        ("api.exemplo.com", ["api.exemplo.com"], True),
        ("API.Exemplo.com.", ["api.exemplo.com"], True),
        ("x.exemplo.com", ["api.exemplo.com"], False),
        ("a.b.exemplo.com", ["*.exemplo.com"], True),
        ("exemplo.com", ["*.exemplo.com"], False),
        ("exemplo.com.evil.com", ["exemplo.com"], False),
        ("evilexemplo.com", ["*.exemplo.com"], False),
    ],
)
def test_domain_allowed(host: str, allowed: list[str], ok: bool) -> None:
    assert domain_allowed(host, allowed) is ok


@pytest.mark.parametrize(
    "url",
    [
        "http://api.exemplo.com/",
        "https://api.exemplo.com:8443/",
        "https://user:senha@api.exemplo.com/",
        "https://outro.com/",
        "https://127.0.0.1/",
        "ftp://api.exemplo.com/",
    ],
)
def test_check_target_refuses(url: str) -> None:
    with pytest.raises(ToolValidationError):
        check_target(url, ["api.exemplo.com", "127.0.0.1"])


def mock_client(handler: Any) -> Any:
    return lambda: httpx.AsyncClient(transport=httpx.MockTransport(handler))


async def test_http_get_reads_html_as_text() -> None:
    def handler(req: httpx.Request) -> httpx.Response:
        assert req.url.host == "api.exemplo.com"
        html = "<html><style>x{}</style><body><h1>Título</h1><p>Olá &amp; até</p></body></html>"
        return httpx.Response(200, headers={"content-type": "text/html; charset=utf-8"}, text=html)

    run = make_http_get(mock_client(handler))
    out = await run(
        {"url": "https://api.exemplo.com/p?token=segredo"},
        ctx(sec(), allowed_domains=["api.exemplo.com"]),
    )
    assert "Título\nOlá & até" in out.content
    assert "x{}" not in out.content
    assert "segredo" not in out.summary and "segredo" not in out.content.split("\n", 1)[0]


async def test_http_get_follows_redirect_only_to_allowed_domain() -> None:
    def handler(req: httpx.Request) -> httpx.Response:
        if req.url.path == "/ok":
            return httpx.Response(302, headers={"location": "/final"})
        if req.url.path == "/final":
            return httpx.Response(200, headers={"content-type": "application/json"}, text='{"a":1}')
        return httpx.Response(302, headers={"location": "https://interno.corp/admin"})

    run = make_http_get(mock_client(handler))
    c = ctx(sec(), allowed_domains=["api.exemplo.com"])
    out = await run({"url": "https://api.exemplo.com/ok"}, c)
    assert '"a": 1' in out.content
    with pytest.raises(ToolValidationError, match=r"interno\.corp"):
        await run({"url": "https://api.exemplo.com/fora"}, c)


async def test_http_get_refuses_binary_and_truncates_large() -> None:
    big = "a" * (http_get_module.MAX_BYTES + 10)

    def handler(req: httpx.Request) -> httpx.Response:
        if req.url.path == "/img":
            return httpx.Response(200, headers={"content-type": "image/png"}, content=b"\x89PNG")
        return httpx.Response(200, headers={"content-type": "text/plain"}, text=big)

    run = make_http_get(mock_client(handler))
    c = ctx(sec(), allowed_domains=["api.exemplo.com"])
    with pytest.raises(Exception, match="tipo de conteúdo"):
        await run({"url": "https://api.exemplo.com/img"}, c)
    out = await run({"url": "https://api.exemplo.com/big"}, c)
    assert "cortada em 1 MB" in out.content
    assert len(out.content) < http_get_module.MAX_BYTES + 200


async def test_http_get_without_allowed_domains_is_refused() -> None:
    run = make_http_get(mock_client(lambda r: httpx.Response(200)))
    with pytest.raises(ToolValidationError, match="nenhum domínio"):
        await run({"url": "https://api.exemplo.com/"}, ctx(sec()))


async def test_http_get_blocks_domain_that_resolves_to_internal_ip(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    async def fake_getaddrinfo(host: str, port: int, **_: Any) -> list[Any]:
        return [(socket.AF_INET, socket.SOCK_STREAM, 6, "", ("10.0.0.5", port))]

    monkeypatch.setattr("app.security.egress.anyio.getaddrinfo", fake_getaddrinfo)
    run = make_http_get(http_get_module.default_client_factory(2))
    with pytest.raises(ToolValidationError, match="interno"):
        await run(
            {"url": "https://api.exemplo.com/"}, ctx(sec(), allowed_domains=["api.exemplo.com"])
        )


def test_html_to_text_and_redact_url() -> None:
    assert html_to_text("<p>a</p><script>alert(1)</script><p>b</p>") == "a\nb"
    assert redact_url("https://u:p@api.exemplo.com/x?k=1#f") == "https://api.exemplo.com/x"


# ------------------------------------------------------------- runtime


def fake_tool(name: str, run: Any, *, risk: RiskLevel = RiskLevel.READ, **kw: Any) -> Tool:
    return Tool(
        definition=ToolDefinition(
            name=name,
            version="1",
            description=name,
            input_schema={
                "type": "object",
                "properties": {"q": {"type": "string", "maxLength": 5}},
                "additionalProperties": False,
            },
            risk=risk,
            idempotent=True,
            **kw,
        ),
        run=run,
        resume_safe=True,
    )


async def echo(args: dict[str, Any], c: ToolContext) -> ToolOutput:
    return ToolOutput(content=f"eco {args.get('q', '')}", summary="eco")


async def no_cancel() -> None:
    return None


async def test_available_requires_snapshot_scope_and_no_killswitch(redis: Redis) -> None:
    tools = {
        "eco": fake_tool("eco", echo),
        "sem_escopo": fake_tool("sem_escopo", echo),
        # Risco alto também é oferecido: quem pede aprovação é o worker.
        "perigosa": fake_tool("perigosa", echo, risk=RiskLevel.WRITE),
        "desligada": fake_tool("desligada", echo),
        "fora_do_agente": fake_tool("fora_do_agente", echo),
    }
    rt = ToolRuntime(tools, redis)
    a = agent("eco", "sem_escopo", "perigosa", "desligada", "inexistente")
    s = sec("eco", "perigosa", "desligada", "fora_do_agente", "inexistente")
    await redis.set(killswitch_key("desligada"), "1", ex=30)
    try:
        names = [d.name for d in await rt.available(a, s, supports_tools=True)]
        assert names == ["eco", "perigosa"]
        assert await rt.available(a, s, supports_tools=False) == []
    finally:
        await redis.delete(killswitch_key("desligada"))


async def test_run_reauthorizes_validates_and_never_raises_tool_errors(redis: Redis) -> None:
    async def boom(args: dict[str, Any], c: ToolContext) -> ToolOutput:
        raise RuntimeError("detalhe interno")

    rt = ToolRuntime({"eco": fake_tool("eco", echo), "boom": fake_tool("boom", boom)}, redis)
    a, s = agent("eco", "boom"), sec("eco", "boom")

    async def call(name: str, **args: Any) -> Any:
        return await rt.run(
            ToolCallRequest(id="c1", name=name, arguments=args),
            agent=a,
            ctx=ctx(s),
            check_cancel=no_cancel,
        )

    ok = await call("eco", q="oi")
    assert ok.result.ok and ok.result.content == "eco oi"
    nope = await call("nao_existe")
    assert (nope.result.ok, nope.result.error_code) == (False, "tool_not_found")
    invalid = await call("eco", q="longo demais", extra=1)
    assert invalid.result.error_code == "tool_invalid_arguments"
    crashed = await call("boom")
    assert crashed.result.error_code == "tool_execution_failed"
    assert "detalhe interno" not in crashed.result.content

    # Sem o escopo no token, a ferramenta é recusada mesmo estando no agente.
    denied = await rt.run(
        ToolCallRequest(id="c2", name="eco", arguments={}),
        agent=a,
        ctx=ctx(sec()),
        check_cancel=no_cancel,
    )
    assert denied.result.error_code == "policy_denied"


async def test_run_times_out_truncates_and_stops_on_cancel(redis: Redis) -> None:
    async def slow(args: dict[str, Any], c: ToolContext) -> ToolOutput:
        await asyncio.sleep(10)
        return ToolOutput(content="tarde", summary="")

    async def big(args: dict[str, Any], c: ToolContext) -> ToolOutput:
        return ToolOutput(content="x" * 50, summary="grande")

    rt = ToolRuntime(
        {
            "slow": fake_tool("slow", slow, timeout_seconds=0.2),
            "big": fake_tool("big", big, max_output_chars=10),
        },
        redis,
    )
    a, s = agent("slow", "big"), sec("slow", "big")
    timed = await rt.run(
        ToolCallRequest(id="c", name="slow", arguments={}),
        agent=a,
        ctx=ctx(s),
        check_cancel=no_cancel,
        poll_seconds=0.05,
    )
    assert timed.result.error_code == "tool_timeout"
    cut = await rt.run(
        ToolCallRequest(id="c", name="big", arguments={}),
        agent=a,
        ctx=ctx(s),
        check_cancel=no_cancel,
    )
    assert cut.result.truncated and cut.result.content.startswith("x" * 10)

    async def cancelled() -> None:
        raise Cancelled("parou")

    with pytest.raises(Cancelled):
        await rt.run(
            ToolCallRequest(id="c", name="slow", arguments={}),
            agent=agent("slow"),
            ctx=ctx(s),
            check_cancel=cancelled,
            poll_seconds=0.05,
        )


# ------------------------------------------------- breaker e orçamento


async def test_circuit_breaker_opens_after_threshold(redis: Redis) -> None:
    breaker = CircuitBreaker(redis, threshold=3, window_seconds=10, open_seconds=1)
    provider = uuid.uuid4()
    await breaker.check(provider)
    assert not await breaker.failure(provider)
    await breaker.success(provider)  # sucesso zera a contagem
    assert not await breaker.failure(provider)
    assert not await breaker.failure(provider)
    assert await breaker.failure(provider)
    with pytest.raises(ProviderUnavailable):
        await breaker.check(provider)
    await asyncio.sleep(1.1)
    await breaker.check(provider)


async def test_org_budget_reservations_are_atomic(redis: Redis) -> None:
    budget = OrgBudget(redis)
    org = uuid.uuid4()

    async def reserve() -> str | None:
        try:
            return await budget.reserve(
                org,
                budget=Decimal("1.00"),
                spent=Decimal("0.40"),
                amount=Decimal("0.10"),
                ttl_seconds=30,
            )
        except OrgBudgetExceeded:
            return None

    results = await asyncio.gather(*(reserve() for _ in range(20)))
    granted = [r for r in results if r]
    assert len(granted) == 6  # 0,40 + 6 reservas de 0,10 = 1,00
    await budget.release(granted[0])
    assert await reserve() is not None
    for r in granted[1:]:
        await budget.release(r)


async def test_org_budget_reservation_expires(redis: Redis) -> None:
    budget = OrgBudget(redis)
    org = uuid.uuid4()
    await budget.reserve(
        org, budget=Decimal(1), spent=Decimal(0), amount=Decimal("0.9"), ttl_seconds=0.2
    )
    with pytest.raises(OrgBudgetExceeded):
        await budget.reserve(
            org, budget=Decimal(1), spent=Decimal(0), amount=Decimal("0.2"), ttl_seconds=30
        )
    await asyncio.sleep(0.3)
    # Reserva de um worker que caiu não trava o limite para sempre.
    await budget.reserve(
        org, budget=Decimal(1), spent=Decimal(0), amount=Decimal("0.2"), ttl_seconds=30
    )
