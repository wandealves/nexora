"""Infraestrutura dos testes de integração (Postgres, Redis e RabbitMQ reais).

Os testes são pulados sem TEST_DATABASE_URL (admin do Postgres). Cada teste
ganha um banco novo com as migrações de ai-platform-api/migrations, aplicadas
aqui direto (o Go é o dono do schema; o engine só lê os arquivos).
"""

import base64
import json
import os
import re
import secrets
import uuid
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from decimal import Decimal
from pathlib import Path
from typing import Any
from urllib.parse import quote, urlencode, urlsplit, urlunsplit

import psycopg
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from psycopg.types.json import Jsonb

MIGRATIONS = Path(__file__).resolve().parents[2] / "ai-platform-api" / "migrations"
CREDENTIALS_KEY = bytes(range(32))


def admin_url() -> str | None:
    return os.environ.get("TEST_DATABASE_URL")


def with_database(url: str, name: str, role: str | None = None) -> str:
    parts = urlsplit(url)
    query = parts.query
    if role:
        query = (query + "&" if query else "") + urlencode(
            {"options": f"-c role={role}"}, quote_via=quote
        )
    return urlunsplit((parts.scheme, parts.netloc, "/" + name, query, ""))


def _up_section(sql: str) -> str:
    up = sql.split("-- +goose Down", 1)[0]
    return re.sub(r"^-- \+goose .*$", "", up, flags=re.MULTILINE)


def create_database(admin: str) -> str:
    name = "nexora_enginetest_" + secrets.token_hex(6)
    with psycopg.connect(admin, autocommit=True) as conn:
        conn.execute(f'CREATE DATABASE "{name}"')
    url = with_database(admin, name)
    with psycopg.connect(url, autocommit=True) as conn:
        for path in sorted(MIGRATIONS.glob("*.sql")):
            conn.execute(_up_section(path.read_text()))
    return url


def drop_database(admin: str, url: str) -> None:
    name = urlsplit(url).path.lstrip("/")
    with psycopg.connect(admin, autocommit=True) as conn:
        conn.execute(f'DROP DATABASE IF EXISTS "{name}" WITH (FORCE)')


@dataclass
class Seed:
    org: uuid.UUID
    user: uuid.UUID
    agent: uuid.UUID
    version: uuid.UUID
    model: uuid.UUID
    provider: uuid.UUID
    conversation: uuid.UUID
    message: uuid.UUID
    run: uuid.UUID
    fallback_model: uuid.UUID | None = None
    task: uuid.UUID | None = None


def snapshot(
    agent_id: uuid.UUID,
    model_id: uuid.UUID,
    provider_id: uuid.UUID,
    model_name: str,
    *,
    fallback: dict[str, Any] | None = None,
    limits: dict[str, Any] | None = None,
    context_window: int = 8000,
    tools: list[dict[str, Any]] | None = None,
    autonomy: str = "assistant",
) -> dict[str, Any]:
    return {
        "schema_version": 1,
        "agent_id": str(agent_id),
        "version": 1,
        "draft_revision": 1,
        "name": "Atendente",
        "description": "",
        "role": "Suporte",
        "personality": "",
        "instructions": "Responda com educação.",
        "objectives": [],
        "autonomy_level": autonomy,
        "model": {
            "id": str(model_id),
            "provider_id": str(provider_id),
            "name": model_name,
            "capabilities": {
                "context_window": context_window,
                "max_output_tokens": 512,
                "supports_tools": True,
                "supports_streaming": True,
            },
        },
        "fallback_model": fallback,
        "generation": {"temperature": None, "top_p": None, "max_output_tokens": 512},
        "limits": limits
        or {
            "max_iterations": 10,
            "max_tool_calls": 20,
            "max_total_tokens": 200000,
            "max_cost_usd": "0.50",
            "timeout_seconds": 60,
        },
        "tools": tools or [],
    }


# Riscos das ferramentas que não são de leitura (iguais ao catálogo).
RISKS = {
    "memory_save": "draft",
    "fs_write": "write",
    "fs_edit": "write",
    "shell_exec": "write",
    "fs_delete": "destructive",
}


def seed(
    db_url: str,
    *,
    base_url: str,
    model_name: str = "fake-echo",
    api_key: str | None = None,
    fallback_name: str | None = None,
    input_price: Decimal = Decimal(0),
    limits: dict[str, Any] | None = None,
    deadline_seconds: int = 60,
    context_window: int = 8000,
    history: list[tuple[str, str]] | None = None,
    message: str = "Olá",
    tools: list[str | tuple[str, dict[str, Any]]] | None = None,
    task: bool = False,
    autonomy: str = "assistant",
) -> Seed:
    """Cria organização, usuário, provedor, modelo, agente publicado, conversa,
    mensagem e um Run 'queued', como o Go faria."""
    with psycopg.connect(db_url, autocommit=True) as conn:
        tag = secrets.token_hex(4)
        org = conn.execute(
            "INSERT INTO organizations (name, slug) VALUES (%s, %s) RETURNING id",
            ("Org " + tag, "org-" + tag),
        ).fetchone()[0]  # type: ignore[index]
        user = conn.execute(
            "INSERT INTO users (name, email, password_hash) VALUES (%s, %s, 'x') RETURNING id",
            ("User " + tag, f"u{tag}@exemplo.com"),
        ).fetchone()[0]  # type: ignore[index]
        conn.execute(
            "INSERT INTO memberships (organization_id, user_id, role)"
            " VALUES (%s, %s, 'organization_owner')",
            (org, user),
        )
        ws = conn.execute(
            "INSERT INTO workspaces (organization_id, owner_user_id, name, is_default)"
            " VALUES (%s, %s, 'Geral', true) RETURNING id",
            (org, user),
        ).fetchone()[0]  # type: ignore[index]
        cred = None
        if api_key is not None:
            cred = uuid.uuid4()
            nonce = secrets.token_bytes(12)
            ct = AESGCM(CREDENTIALS_KEY).encrypt(nonce, api_key.encode(), org.bytes + cred.bytes)
            conn.execute(
                "INSERT INTO credentials (id, organization_id, owner_user_id, kind, key_id,"
                " nonce, ciphertext) VALUES (%s, %s, %s, 'api_key', 'c1', %s, %s)",
                (cred, org, user, nonce, ct),
            )
        provider = conn.execute(
            "INSERT INTO ai_providers (organization_id, owner_user_id, name, type, base_url,"
            " credential_id, timeout_seconds) VALUES (%s, %s, 'Fake', 'openai_compatible', %s,"
            " %s, 10) RETURNING id",
            (org, user, base_url, cred),
        ).fetchone()[0]  # type: ignore[index]
        caps = Jsonb(
            {
                "context_window": context_window,
                "max_output_tokens": 512,
                "supports_tools": True,
                "supports_streaming": True,
            }
        )

        def model(name: str) -> uuid.UUID:
            return conn.execute(  # type: ignore[index, no-any-return]
                "INSERT INTO ai_models (organization_id, owner_user_id, provider_id, name,"
                " capabilities, input_price_per_mtok, output_price_per_mtok)"
                " VALUES (%s, %s, %s, %s, %s, %s, %s) RETURNING id",
                (org, user, provider, name, caps, input_price, input_price),
            ).fetchone()[0]

        model_id = model(model_name)
        fallback_id = model(fallback_name) if fallback_name else None
        agent = uuid.uuid4()
        fallback = None
        if fallback_id:
            fallback = {
                "id": str(fallback_id),
                "provider_id": str(provider),
                "name": fallback_name,
                "capabilities": caps.obj,
            }
        snap = snapshot(
            agent,
            model_id,
            provider,
            model_name,
            fallback=fallback,
            limits=limits,
            context_window=context_window,
            autonomy=autonomy,
            tools=[
                {
                    "name": t if isinstance(t, str) else t[0],
                    "version": "1",
                    "risk": RISKS.get(t if isinstance(t, str) else t[0], "read"),
                    "config": {} if isinstance(t, str) else t[1],
                }
                for t in tools or []
            ],
        )
        conn.execute(
            "INSERT INTO agents (id, organization_id, owner_user_id, workspace_id, name,"
            " instructions, model_id, fallback_model_id, status)"
            " VALUES (%s, %s, %s, %s, 'Atendente', 'x', %s, %s, 'active')",
            (agent, org, user, ws, model_id, fallback_id),
        )
        version = conn.execute(
            "INSERT INTO agent_versions (organization_id, owner_user_id, agent_id, version,"
            " snapshot, model_id, fallback_model_id, draft_revision)"
            " VALUES (%s, %s, %s, 1, %s, %s, %s, 1) RETURNING id",
            (org, user, agent, Jsonb(snap), model_id, fallback_id),
        ).fetchone()[0]  # type: ignore[index]
        conn.execute("UPDATE agents SET current_version_id = %s WHERE id = %s", (version, agent))
        conv = conn.execute(
            "INSERT INTO conversations (organization_id, owner_user_id, workspace_id, agent_id)"
            " VALUES (%s, %s, %s, %s) RETURNING id",
            (org, user, ws, agent),
        ).fetchone()[0]  # type: ignore[index]
        for role, content in history or []:
            conn.execute(
                "INSERT INTO messages (organization_id, owner_user_id, conversation_id, role,"
                " content) VALUES (%s, %s, %s, %s, %s)",
                (org, user, conv, role, content),
            )
        msg = conn.execute(
            "INSERT INTO messages (organization_id, owner_user_id, conversation_id, role, content)"
            " VALUES (%s, %s, %s, 'user', %s) RETURNING id",
            (org, user, conv, message),
        ).fetchone()[0]  # type: ignore[index]
        run_limits = snap["limits"]
        task_id = None
        if task:
            task_id = conn.execute(
                "INSERT INTO tasks (organization_id, owner_user_id, workspace_id, agent_id,"
                " title, input) VALUES (%s, %s, %s, %s, 'Tarefa', %s) RETURNING id",
                (org, user, ws, agent, message),
            ).fetchone()[0]  # type: ignore[index]
        run = conn.execute(
            "INSERT INTO task_executions (organization_id, owner_user_id, conversation_id,"
            " task_id, agent_version_id, idempotency_key, limits, deadline, correlation_id)"
            " VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s) RETURNING id",
            (
                org,
                user,
                None if task else conv,
                task_id,
                version,
                f"msg:{msg}",
                Jsonb(run_limits),
                datetime.now(UTC) + timedelta(seconds=deadline_seconds),
                "corr-" + tag,
            ),
        ).fetchone()[0]  # type: ignore[index]
    return Seed(
        org=org,
        user=user,
        agent=agent,
        version=version,
        model=model_id,
        provider=provider,
        conversation=conv,
        message=msg,
        run=run,
        fallback_model=fallback_id,
        task=task_id,
    )


def query(db_url: str, sql: str, *params: Any) -> list[tuple[Any, ...]]:
    with psycopg.connect(db_url, autocommit=True) as conn:
        return conn.execute(sql, params).fetchall()


def execute(db_url: str, sql: str, *params: Any) -> None:
    with psycopg.connect(db_url, autocommit=True) as conn:
        conn.execute(sql, params)


def credentials_key_b64() -> str:
    return base64.b64encode(CREDENTIALS_KEY).decode()


def dumps(obj: Any) -> bytes:
    return json.dumps(obj, default=str).encode()
