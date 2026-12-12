"""Configuração do processo, lida de variáveis de ambiente com prefixo ENGINE_."""

import os
import socket

from pydantic import Field, PostgresDsn, RedisDsn
from pydantic_settings import BaseSettings, SettingsConfigDict


def _default_worker_id() -> str:
    return f"{socket.gethostname()}-{os.getpid()}"


class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_prefix="ENGINE_", frozen=True)

    env: str = "development"
    # Conecta como nexora_engine (sujeita a RLS).
    database_url: PostgresDsn = Field(
        default=PostgresDsn("postgresql://nexora_engine@localhost:5432/nexora")
    )
    redis_url: RedisDsn = Field(default=RedisDsn("redis://localhost:6379/0"))
    rabbitmq_url: str = "amqp://guest:guest@localhost:5672/"
    readiness_timeout_seconds: float = 2.0

    # Consumidor de comandos e workers (desligado nos testes da API HTTP).
    consumer_enabled: bool = True
    max_concurrent_runs: int = Field(default=8, ge=1)
    worker_id: str = Field(default_factory=_default_worker_id)
    lease_seconds: int = Field(default=30, ge=5)
    heartbeat_seconds: float = Field(default=10, gt=0)

    # Context token: chave pública Ed25519 do Go (PEM em base64), seção 4.3.
    context_public_key: str = ""
    context_audience: str = "nexora-engine"
    context_issuer: str = "nexora-api"

    # Chaves AES-256 das credenciais (as mesmas do Go, seção 14).
    credentials_key_id: str = "c1"
    credentials_key: str = ""  # base64 de 32 bytes
    credentials_old_keys: str = ""  # key_id:base64,key_id:base64

    # host:porta internos liberados (ex.: ollama:11434), como no Go.
    provider_allowed_hosts: str = ""

    # Embeddings da plataforma (memórias): serviço do operador, não do usuário.
    embeddings_url: str = "http://localhost:11434"
    embeddings_model: str = "bge-m3"
    # Similaridade mínima (cosseno) para uma memória entrar no resultado.
    memory_min_score: float = Field(default=0.3, ge=0, le=1)

    # sandbox-runner: arquivos e comandos dos agentes (fatia 6).
    runner_url: str = "http://localhost:8100"
    runner_token: str = ""

    # Stream de eventos por conversa (lido pelo SSE do Go).
    events_stream_maxlen: int = Field(default=1000, ge=10)
    events_stream_ttl_seconds: int = Field(default=3600, ge=60)

    @property
    def allowed_hosts(self) -> list[str]:
        return [h.strip() for h in self.provider_allowed_hosts.split(",") if h.strip()]
