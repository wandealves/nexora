"""Ponta a ponta no engine: comando no RabbitMQ → Run → provedor falso por HTTP."""

import asyncio
import base64
import os
import secrets
import time
import uuid
from collections.abc import AsyncIterator

import aio_pika
import jwt
import pytest
import uvicorn
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.serialization import (
    Encoding,
    NoEncryption,
    PrivateFormat,
    PublicFormat,
)
from psycopg_pool import AsyncConnectionPool
from redis.asyncio import Redis

from app.runtime.consumer import CommandConsumer
from app.runtime.events import EventPublisher
from app.runtime.worker import RunWorker
from app.security.contexttoken import ContextTokenVerifier
from app.security.credentials import Keyring
from app.security.egress import EgressPolicy
from app.store import Store
from tests import fake_llm
from tests.integration import CREDENTIALS_KEY, Seed, dumps, query, seed

KEY = Ed25519PrivateKey.generate()
PRIV = KEY.private_bytes(Encoding.PEM, PrivateFormat.PKCS8, NoEncryption()).decode()
PUB = base64.b64encode(
    KEY.public_key().public_bytes(Encoding.PEM, PublicFormat.SubjectPublicKeyInfo)
).decode()


@pytest.fixture
async def llm_port() -> AsyncIterator[int]:
    config = uvicorn.Config(fake_llm.app, host="127.0.0.1", port=0, log_level="warning")
    server = uvicorn.Server(config)
    task = asyncio.create_task(server.serve())
    while not server.started:
        await asyncio.sleep(0.02)
    port: int = server.servers[0].sockets[0].getsockname()[1]
    fake_llm.received.clear()
    yield port
    server.should_exit = True
    await task


@pytest.fixture
def rabbit_url() -> str:
    url = os.environ.get("TEST_RABBITMQ_URL")
    if not url:
        pytest.skip("TEST_RABBITMQ_URL não definido; teste de integração pulado")
    return url


@pytest.fixture
async def consumer(
    engine_pool: AsyncConnectionPool, redis: Redis, rabbit_url: str, llm_port: int
) -> AsyncIterator[tuple[CommandConsumer, str]]:
    names = "test.commands." + secrets.token_hex(4)
    store = Store(engine_pool)
    worker = RunWorker(
        store=store,
        events=EventPublisher(redis, maxlen=1000, ttl_seconds=600),
        redis=redis,
        keyring=Keyring({"c1": CREDENTIALS_KEY}),
        egress=EgressPolicy([f"127.0.0.1:{llm_port}"]),
        worker_id="w-consumer",
        lease_seconds=30,
        heartbeat_seconds=1,
    )
    c = CommandConsumer(
        url=rabbit_url,
        store=store,
        verifier=ContextTokenVerifier(PUB, audience="nexora-engine", issuer="nexora-api"),
        worker=worker,
        max_concurrent=4,
        exchange=names,
        queue=names,
    )
    await c.start()
    try:
        yield c, names
    finally:
        await c.stop()
        conn = await aio_pika.connect(rabbit_url)
        async with conn:
            ch = await conn.channel()
            await ch.queue_delete(names)
            await ch.exchange_delete(names)


def token(s: Seed, *, org: uuid.UUID | None = None) -> str:
    now = int(time.time())
    return jwt.encode(
        {
            "iss": "nexora-api",
            "aud": "nexora-engine",
            "sub": str(s.user),
            "org": str(org or s.org),
            "run": str(s.run),
            "agv": str(s.version),
            "scopes": [],
            "iat": now,
            "exp": now + 120,
            "jti": secrets.token_hex(8),
        },
        PRIV,
        algorithm="EdDSA",
    )


async def publish(
    rabbit_url: str, exchange: str, s: Seed, tok: str, command_id: uuid.UUID | None = None
) -> None:
    body = {
        "type": "run.start",
        "command_id": str(command_id or uuid.uuid4()),
        "idempotency_key": f"msg:{s.message}",
        "run_id": str(s.run),
        "task": {
            "kind": "conversation_message",
            "conversation_id": str(s.conversation),
            "input_message_id": str(s.message),
        },
        "agent_version_id": str(s.version),
        "context_token": tok,
        "limits": {
            "max_iterations": 10,
            "max_tool_calls": 20,
            "max_total_tokens": 200000,
            "max_cost_usd": "0.50",
            "timeout_seconds": 60,
        },
    }
    conn = await aio_pika.connect(rabbit_url)
    async with conn:
        ch = await conn.channel()
        ex = await ch.get_exchange(exchange)
        await ex.publish(aio_pika.Message(dumps(body), delivery_mode=2), routing_key="run.start")


async def wait_status(db: str, s: Seed, *statuses: str, timeout: float = 10) -> str:
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        status: str = query(db, "SELECT status FROM task_executions WHERE id = %s", s.run)[0][0]
        if status in statuses:
            return status
        await asyncio.sleep(0.05)
    raise AssertionError(f"run continuou em {status}")


async def test_command_runs_against_http_provider(
    db_url: str, consumer: tuple[CommandConsumer, str], rabbit_url: str, llm_port: int
) -> None:
    _, names = consumer
    s = seed(db_url, base_url=f"http://127.0.0.1:{llm_port}/v1", api_key="sk-fake")
    cid = uuid.uuid4()
    await publish(rabbit_url, names, s, token(s), cid)
    assert await wait_status(db_url, s, "succeeded", "failed") == "succeeded"
    content = query(
        db_url,
        "SELECT content FROM messages WHERE role = 'assistant' AND conversation_id = %s",
        s.conversation,
    )
    assert content == [("Você disse: Olá",)]
    assert fake_llm.received[0]["authorization"] == "Bearer sk-fake"

    # Reentrega do mesmo comando: ignorada, sem nova chamada ao provedor.
    await publish(rabbit_url, names, s, token(s), cid)
    await asyncio.sleep(0.5)
    assert len(fake_llm.received) == 1


async def test_token_of_other_org_is_refused(
    db_url: str, consumer: tuple[CommandConsumer, str], rabbit_url: str, llm_port: int
) -> None:
    _, names = consumer
    s = seed(db_url, base_url=f"http://127.0.0.1:{llm_port}/v1")
    other = seed(db_url, base_url=f"http://127.0.0.1:{llm_port}/v1")
    # Token válido, mas emitido para outra organização: o Run fica invisível.
    await publish(rabbit_url, names, s, token(s, org=other.org))
    # Token com assinatura de outra chave: recusado antes de tocar no banco.
    forged = jwt.encode({"sub": "x"}, Ed25519PrivateKey.generate(), algorithm="EdDSA")
    await publish(rabbit_url, names, s, forged)
    await asyncio.sleep(1)
    assert query(db_url, "SELECT status FROM task_executions WHERE id = %s", s.run) == [("queued",)]
    assert fake_llm.received == []


async def test_provider_outside_allowlist_is_blocked(
    db_url: str, consumer: tuple[CommandConsumer, str], rabbit_url: str, llm_port: int
) -> None:
    _, names = consumer
    # Mesmo servidor, por outro nome: "localhost" não está na lista liberada.
    s = seed(db_url, base_url=f"http://localhost:{llm_port}/v1")
    await publish(rabbit_url, names, s, token(s))
    assert await wait_status(db_url, s, "succeeded", "failed") == "failed"
    assert query(db_url, "SELECT error_code FROM task_executions WHERE id = %s", s.run) == [
        ("blocked_destination",)
    ]
    assert fake_llm.received == []
