"""Configuração do processo, lida de variáveis de ambiente com prefixo ENGINE_."""

from pydantic import Field, PostgresDsn, RedisDsn
from pydantic_settings import BaseSettings, SettingsConfigDict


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
