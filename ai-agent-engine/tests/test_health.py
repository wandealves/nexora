from collections.abc import Mapping

import httpx
import pytest

from app.health import Check
from app.main import create_app
from app.settings import Settings


async def _ok() -> None:
    return None


async def _fail() -> None:
    raise ConnectionError("down")


def _client(checks: Mapping[str, Check]) -> httpx.AsyncClient:
    app = create_app(Settings(readiness_timeout_seconds=0.5), checks=checks)
    return httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://engine")


async def test_health() -> None:
    async with _client({}) as client:
        resp = await client.get("/health")
    assert resp.status_code == 200
    assert resp.json() == {"status": "ok"}


async def test_ready_when_all_dependencies_respond() -> None:
    async with _client({"postgres": _ok, "redis": _ok}) as client:
        resp = await client.get("/ready")
    assert resp.status_code == 200
    assert resp.json() == {"status": "ok", "checks": {"postgres": "ok", "redis": "ok"}}


@pytest.mark.parametrize("failing", ["postgres", "redis"])
async def test_ready_degraded_when_a_dependency_fails(failing: str) -> None:
    checks: dict[str, Check] = {"postgres": _ok, "redis": _ok}
    checks[failing] = _fail
    async with _client(checks) as client:
        resp = await client.get("/ready")
    assert resp.status_code == 503
    body = resp.json()
    assert body["status"] == "degraded"
    assert body["checks"][failing] == "error"
