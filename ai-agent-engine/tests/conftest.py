import os
from collections.abc import AsyncIterator, Iterator

import pytest
from psycopg_pool import AsyncConnectionPool
from redis.asyncio import Redis

from tests.integration import admin_url, create_database, drop_database, with_database


@pytest.fixture
def db_url() -> Iterator[str]:
    admin = admin_url()
    if not admin:
        pytest.skip("TEST_DATABASE_URL não definido; teste de integração pulado")
    url = create_database(admin)
    try:
        yield url
    finally:
        drop_database(admin, url)


@pytest.fixture
async def engine_pool(db_url: str) -> AsyncIterator[AsyncConnectionPool]:
    name = db_url.rsplit("/", 1)[1].split("?", 1)[0]
    url = with_database(db_url, name, role="nexora_engine")
    pool: AsyncConnectionPool = AsyncConnectionPool(url, min_size=1, max_size=5, open=False)
    await pool.open(wait=True, timeout=10)
    try:
        yield pool
    finally:
        await pool.close()


@pytest.fixture
async def redis() -> AsyncIterator[Redis]:
    url = os.environ.get("TEST_REDIS_URL")
    if not url:
        pytest.skip("TEST_REDIS_URL não definido; teste de integração pulado")
    client = Redis.from_url(url)
    try:
        yield client
    finally:
        await client.aclose()
