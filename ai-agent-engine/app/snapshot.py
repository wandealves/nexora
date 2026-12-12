"""Snapshot da versão publicada do agente (spec, seção 5.2.1)."""

from decimal import Decimal
from typing import Any
from uuid import UUID

from pydantic import BaseModel, ConfigDict

from app.contracts import ContextError, ModelCapabilities

SUPPORTED_SCHEMA_VERSIONS = frozenset({1})


class UnsupportedSnapshot(ContextError):
    code = "unsupported_snapshot"


class SnapshotModel(BaseModel):
    model_config = ConfigDict(extra="ignore")

    id: UUID
    provider_id: UUID
    name: str
    capabilities: ModelCapabilities


class SnapshotGeneration(BaseModel):
    model_config = ConfigDict(extra="ignore")

    temperature: float | None = None
    top_p: float | None = None
    max_output_tokens: int


class SnapshotLimits(BaseModel):
    model_config = ConfigDict(extra="ignore")

    max_iterations: int
    max_tool_calls: int
    max_total_tokens: int
    max_cost_usd: Decimal
    timeout_seconds: int


class SnapshotTool(BaseModel):
    model_config = ConfigDict(extra="ignore")

    name: str
    version: str
    risk: str
    config: dict[str, Any] = {}


class AgentSnapshot(BaseModel):
    model_config = ConfigDict(extra="ignore")

    schema_version: int
    agent_id: UUID
    version: int
    name: str
    description: str = ""
    role: str = ""
    personality: str = ""
    instructions: str
    objectives: list[str] = []
    autonomy_level: str
    model: SnapshotModel
    fallback_model: SnapshotModel | None = None
    generation: SnapshotGeneration
    limits: SnapshotLimits
    tools: list[SnapshotTool] = []

    @classmethod
    def parse(cls, raw: dict[str, Any]) -> AgentSnapshot:
        if raw.get("schema_version") not in SUPPORTED_SCHEMA_VERSIONS:
            raise UnsupportedSnapshot("versão do agente em formato desconhecido")
        return cls.model_validate(raw)
