"""Comandos Go → engine pela fila engine.commands (spec, seção 4.2)."""

from typing import Any, Literal
from uuid import UUID

from pydantic import BaseModel, ConfigDict

from app.contracts import Limits, TaskInput


class RunStartCommand(BaseModel):
    model_config = ConfigDict(extra="ignore", frozen=True)

    type: Literal["run.start"]
    command_id: UUID
    idempotency_key: str
    run_id: UUID
    task: TaskInput
    agent_version_id: UUID
    context_token: str
    limits: Limits
    trace: dict[str, Any] | None = None
