"""Montagem das dependências de execução a partir da configuração."""

from dataclasses import dataclass

from psycopg_pool import AsyncConnectionPool
from redis.asyncio import Redis

from app.memory.embeddings import Embeddings
from app.runtime.consumer import CommandConsumer
from app.runtime.events import EventPublisher
from app.runtime.worker import RunWorker
from app.sandbox.client import RunnerClient
from app.security.contexttoken import ContextTokenVerifier
from app.security.credentials import Keyring
from app.security.egress import EgressPolicy
from app.settings import Settings
from app.store import Store
from app.tools.http_get import default_client_factory
from app.tools.registry import DEFINITIONS, build_tools
from app.tools.runtime import ToolRuntime


@dataclass
class Runtime:
    pool: AsyncConnectionPool
    redis: Redis
    consumer: CommandConsumer
    runner: RunnerClient

    async def close(self) -> None:
        await self.consumer.stop()
        await self.runner.aclose()
        await self.pool.close()
        await self.redis.aclose()


async def start_runtime(settings: Settings) -> Runtime:
    verifier = ContextTokenVerifier(
        settings.context_public_key,
        audience=settings.context_audience,
        issuer=settings.context_issuer,
    )
    keyring = Keyring.from_settings(
        settings.credentials_key_id, settings.credentials_key, settings.credentials_old_keys
    )
    egress = EgressPolicy(settings.allowed_hosts)
    pool: AsyncConnectionPool = AsyncConnectionPool(
        str(settings.database_url), min_size=1, max_size=10, open=False
    )
    await pool.open(wait=True, timeout=10)
    redis = Redis.from_url(str(settings.redis_url))
    store = Store(pool)
    runner = RunnerClient(settings.runner_url, settings.runner_token)
    tools = build_tools(
        store=store,
        embeddings=Embeddings(settings.embeddings_url, settings.embeddings_model),
        http_client=default_client_factory(DEFINITIONS["http_get"].timeout_seconds),
        memory_min_score=settings.memory_min_score,
        runner=runner,
    )
    worker = RunWorker(
        store=store,
        events=EventPublisher(
            redis,
            maxlen=settings.events_stream_maxlen,
            ttl_seconds=settings.events_stream_ttl_seconds,
        ),
        redis=redis,
        keyring=keyring,
        egress=egress,
        worker_id=settings.worker_id,
        lease_seconds=settings.lease_seconds,
        heartbeat_seconds=settings.heartbeat_seconds,
        tools=ToolRuntime(tools, redis),
    )
    consumer = CommandConsumer(
        url=settings.rabbitmq_url,
        store=store,
        verifier=verifier,
        worker=worker,
        max_concurrent=settings.max_concurrent_runs,
    )
    await consumer.start()
    return Runtime(pool=pool, redis=redis, consumer=consumer, runner=runner)
