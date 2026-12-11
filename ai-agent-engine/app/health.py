"""Verificações de prontidão das dependências (Postgres, Redis, RabbitMQ)."""

import asyncio
from collections.abc import Awaitable, Callable, Mapping
from typing import Literal

import aio_pika
import psycopg
from redis.asyncio import Redis

from app.settings import Settings

type Check = Callable[[], Awaitable[None]]
type CheckResult = Literal["ok", "error"]


def default_checks(settings: Settings) -> dict[str, Check]:
    async def postgres() -> None:
        async with await psycopg.AsyncConnection.connect(str(settings.database_url)) as conn:
            await conn.execute("SELECT 1")

    async def redis() -> None:
        client = Redis.from_url(str(settings.redis_url))
        try:
            await client.ping()
        finally:
            await client.aclose()

    async def rabbitmq() -> None:
        conn = await aio_pika.connect(settings.rabbitmq_url)
        await conn.close()

    return {"postgres": postgres, "redis": redis, "rabbitmq": rabbitmq}


async def run_checks(
    checks: Mapping[str, Check], per_check_seconds: float
) -> dict[str, CheckResult]:
    async def one(check: Check) -> CheckResult:
        try:
            async with asyncio.timeout(per_check_seconds):
                await check()
        except Exception:
            return "error"
        return "ok"

    names = list(checks)
    results = await asyncio.gather(*(one(checks[n]) for n in names))
    return dict(zip(names, results, strict=True))
