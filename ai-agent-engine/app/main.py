"""Aplicação FastAPI do Agent Engine (API interna, seção 17 da spec).

O ciclo de vida dos runs é conduzido por mensageria (RabbitMQ). Esta API
expõe só health, readiness e, depois, consultas internas.
"""

from collections.abc import Mapping
from typing import Literal

from fastapi import FastAPI, Response, status
from pydantic import BaseModel

from app.health import Check, CheckResult, default_checks, run_checks
from app.settings import Settings


class HealthStatus(BaseModel):
    status: Literal["ok"] = "ok"


class ReadinessStatus(BaseModel):
    status: Literal["ok", "degraded"]
    checks: dict[str, CheckResult]


def create_app(
    settings: Settings | None = None, checks: Mapping[str, Check] | None = None
) -> FastAPI:
    settings = settings or Settings()
    deps = checks if checks is not None else default_checks(settings)

    app = FastAPI(title="Nexora Agent Engine", version="0.1.0")

    @app.get("/health", response_model=HealthStatus)
    async def health() -> HealthStatus:
        return HealthStatus()

    @app.get(
        "/ready",
        response_model=ReadinessStatus,
        responses={status.HTTP_503_SERVICE_UNAVAILABLE: {"model": ReadinessStatus}},
    )
    async def ready(response: Response) -> ReadinessStatus:
        results = await run_checks(deps, settings.readiness_timeout_seconds)
        ok = all(r == "ok" for r in results.values())
        if not ok:
            response.status_code = status.HTTP_503_SERVICE_UNAVAILABLE
        return ReadinessStatus(status="ok" if ok else "degraded", checks=results)

    return app


app = create_app()
