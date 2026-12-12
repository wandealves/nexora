"""Aplicação FastAPI do Agent Engine (API interna, seção 17 da spec).

O ciclo de vida dos runs é conduzido por mensageria (RabbitMQ): o consumidor
de comandos roda no lifespan deste processo. A API HTTP expõe health e
readiness.
"""

import logging
from collections.abc import AsyncIterator, Mapping
from contextlib import asynccontextmanager
from typing import Literal

from fastapi import FastAPI, Response, status
from pydantic import BaseModel

from app.health import Check, CheckResult, default_checks, run_checks
from app.runtime.bootstrap import Runtime, start_runtime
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
    deps = dict(checks) if checks is not None else default_checks(settings)
    state: dict[str, Runtime] = {}

    if checks is None and settings.consumer_enabled:

        async def consumer() -> None:
            runtime = state.get("runtime")
            if runtime is None or not runtime.consumer.connected:
                raise ConnectionError("consumidor de comandos desconectado")

        deps["consumer"] = consumer

    @asynccontextmanager
    async def lifespan(_: FastAPI) -> AsyncIterator[None]:
        logging.basicConfig(level=logging.INFO)
        if settings.consumer_enabled:
            state["runtime"] = await start_runtime(settings)
        try:
            yield
        finally:
            runtime = state.pop("runtime", None)
            if runtime is not None:
                await runtime.close()

    app = FastAPI(title="Nexora Agent Engine", version="0.1.0", lifespan=lifespan)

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
