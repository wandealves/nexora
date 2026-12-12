"""Acesso ao Postgres pelo engine (spec, seções 12, 14 e 15).

Toda operação de dados de tenant roda numa transação com
`app.organization_id` e `app.user_id` vindos do context token, para as
políticas de RLS valerem. Nenhum valor do comando, das mensagens ou da saída
do modelo define o tenant.
"""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass
from datetime import datetime
from decimal import Decimal
from typing import Any
from uuid import UUID

from psycopg import AsyncConnection
from psycopg.rows import dict_row
from psycopg.types.json import Jsonb
from psycopg_pool import AsyncConnectionPool

from app.contracts import RunStatus, SecurityContext, StepStatus


@dataclass(frozen=True, slots=True)
class AcquiredRun:
    previous_status: RunStatus
    resume_count: int
    conversation_id: UUID | None
    task_id: UUID | None
    agent_version_id: UUID
    deadline: datetime | None
    input_tokens: int
    output_tokens: int
    cost_usd: Decimal
    correlation_id: str

    @property
    def resumed(self) -> bool:
        return self.previous_status == RunStatus.RUNNING


@dataclass(frozen=True, slots=True)
class ModelRow:
    id: UUID
    name: str
    enabled: bool
    input_price_per_mtok: Decimal
    output_price_per_mtok: Decimal
    provider_id: UUID
    provider_type: str
    base_url: str
    timeout_seconds: int
    credential_id: UUID | None


@dataclass(frozen=True, slots=True)
class CredentialRow:
    key_id: str
    nonce: bytes
    ciphertext: bytes


@dataclass(frozen=True, slots=True)
class MemoryHit:
    id: UUID
    content: str
    source: str
    created_at: datetime
    score: float


@dataclass(frozen=True, slots=True)
class OpenStep:
    type: str
    tool_name: str | None


@dataclass(frozen=True, slots=True)
class ToolExecution:
    run_id: UUID
    tool_name: str
    tool_version: str
    arguments: dict[str, Any]
    summary: str
    ok: bool
    error_code: str | None
    duration_ms: int


@dataclass(frozen=True, slots=True)
class ApprovalRow:
    id: UUID
    status: str
    payload_hash: str
    reason: str | None


@dataclass(frozen=True, slots=True)
class ApprovalRequest:
    run_id: UUID
    agent_id: UUID
    conversation_id: UUID | None
    task_id: UUID | None
    tool_call_id: str
    tool_name: str
    tool_version: str
    risk: str
    arguments_preview: dict[str, Any]
    payload_hash: str
    ttl_seconds: int


@dataclass(frozen=True, slots=True)
class MessageRow:
    id: UUID
    conversation_id: UUID
    role: str
    content: str
    run_id: UUID | None
    created_at: datetime


type Conn = AsyncConnection[dict[str, Any]]

# Máximo de retomadas por Run (spec, 12.3); o dispatcher do Go falha o Run acima disso.
MAX_RESUMES = 2


class Store:
    def __init__(self, pool: AsyncConnectionPool[Any]) -> None:
        self._pool = pool

    @asynccontextmanager
    async def tenant(self, sec: SecurityContext) -> AsyncIterator[Conn]:
        async with self._pool.connection() as conn:
            conn.row_factory = dict_row
            async with conn.transaction():
                await conn.execute(
                    "SELECT set_config('app.organization_id', %s, true),"
                    " set_config('app.user_id', %s, true)",
                    (str(sec.organization_id), str(sec.owner_user_id)),
                )
                yield conn

    async def mark_command(self, command_id: UUID) -> bool:
        """Registra o comando; False se já tinha sido processado (spec, 12.4)."""
        async with self._pool.connection() as conn:
            cur = await conn.execute(
                "INSERT INTO engine_processed_commands (command_id) VALUES (%s)"
                " ON CONFLICT DO NOTHING RETURNING command_id",
                (command_id,),
            )
            return await cur.fetchone() is not None

    # ------------------------------------------------------------ Run

    async def acquire(
        self, sec: SecurityContext, run_id: UUID, worker: str, lease_seconds: int
    ) -> AcquiredRun | None:
        """Queued → Running, ou retomada de Running com lease vencido (12.2)."""
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                """
                WITH prev AS (
                  SELECT id, status FROM task_executions WHERE id = %(id)s FOR UPDATE
                )
                UPDATE task_executions t SET
                  status = 'running',
                  lease_owner = %(worker)s,
                  lease_until = now() + make_interval(secs => %(lease)s),
                  started_at = coalesce(t.started_at, now()),
                  resume_count = t.resume_count
                    + CASE WHEN prev.status = 'running' THEN 1 ELSE 0 END
                FROM prev
                WHERE t.id = prev.id
                  AND (prev.status = 'queued'
                       OR (prev.status = 'running' AND t.lease_until < now()
                           AND t.resume_count < %(max_resumes)s))
                  AND (t.deadline IS NULL OR t.deadline > now())
                RETURNING prev.status AS previous_status, t.resume_count, t.conversation_id,
                          t.task_id, t.agent_version_id, t.deadline, t.input_tokens,
                          t.output_tokens, t.cost_usd, t.correlation_id
                """,
                {
                    "id": run_id,
                    "worker": worker,
                    "lease": lease_seconds,
                    "max_resumes": MAX_RESUMES,
                },
            )
            row = await cur.fetchone()
        if row is None:
            return None
        return AcquiredRun(
            previous_status=RunStatus(row["previous_status"]),
            resume_count=row["resume_count"],
            conversation_id=row["conversation_id"],
            task_id=row["task_id"],
            agent_version_id=row["agent_version_id"],
            deadline=row["deadline"],
            input_tokens=row["input_tokens"],
            output_tokens=row["output_tokens"],
            cost_usd=row["cost_usd"],
            correlation_id=row["correlation_id"],
        )

    async def heartbeat(
        self, sec: SecurityContext, run_id: UUID, worker: str, lease_seconds: int
    ) -> bool:
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                "UPDATE task_executions SET lease_until = now() + make_interval(secs => %s)"
                " WHERE id = %s AND status = 'running' AND lease_owner = %s RETURNING id",
                (lease_seconds, run_id, worker),
            )
            return await cur.fetchone() is not None

    async def finish(
        self,
        sec: SecurityContext,
        run_id: UUID,
        worker: str,
        status: RunStatus,
        error_code: str | None = None,
        error_message: str | None = None,
    ) -> bool:
        """Running → terminal por CAS; False se outra parte já mudou o estado."""
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                "UPDATE task_executions SET status = %s, error_code = %s, error_message = %s,"
                " finished_at = now(), lease_owner = NULL, lease_until = NULL"
                " WHERE id = %s AND status = 'running' AND lease_owner = %s RETURNING id",
                (status.value, error_code, error_message, run_id, worker),
            )
            return await cur.fetchone() is not None

    # ---------------------------------------------------------- aprovações

    async def get_approval(
        self, sec: SecurityContext, run_id: UUID, tool_call_id: str
    ) -> ApprovalRow | None:
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                "SELECT id, status, payload_hash, reason FROM approvals"
                " WHERE run_id = %s AND tool_call_id = %s",
                (run_id, tool_call_id),
            )
            row = await cur.fetchone()
        if row is None:
            return None
        return ApprovalRow(
            id=row["id"],
            status=str(row["status"]),
            payload_hash=row["payload_hash"],
            reason=row["reason"],
        )

    async def pause_for_approval(
        self, sec: SecurityContext, worker: str, req: ApprovalRequest
    ) -> UUID | None:
        """Cria o pedido (se ainda não existe) e põe o Run em waiting_for_approval.

        Tudo numa transação, por CAS no lease: devolve None se o worker já
        não é dono do Run (cancelado, prazo, lease perdido) e nada é gravado.
        """
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                "UPDATE task_executions SET status = 'waiting_for_approval',"
                " waiting_since = now(), lease_owner = NULL, lease_until = NULL"
                " WHERE id = %s AND status = 'running' AND lease_owner = %s RETURNING id",
                (req.run_id, worker),
            )
            if await cur.fetchone() is None:
                return None  # nada foi gravado
            await conn.execute(
                """
                INSERT INTO approvals (organization_id, owner_user_id, run_id, agent_id,
                  conversation_id, task_id, tool_call_id, tool_name, tool_version, risk,
                  arguments_preview, payload_hash, expires_at)
                VALUES (%(org)s, %(owner)s, %(run)s, %(agent)s, %(conv)s, %(task)s, %(call)s,
                  %(tool)s, %(version)s, %(risk)s, %(args)s, %(hash)s,
                  now() + make_interval(secs => %(ttl)s))
                ON CONFLICT (run_id, tool_call_id) DO NOTHING
                """,
                {
                    "org": sec.organization_id,
                    "owner": sec.owner_user_id,
                    "run": req.run_id,
                    "agent": req.agent_id,
                    "conv": req.conversation_id,
                    "task": req.task_id,
                    "call": req.tool_call_id,
                    "tool": req.tool_name,
                    "version": req.tool_version,
                    "risk": req.risk,
                    "args": Jsonb(req.arguments_preview),
                    "hash": req.payload_hash,
                    "ttl": req.ttl_seconds,
                },
            )
            cur = await conn.execute(
                "SELECT id FROM approvals WHERE run_id = %s AND tool_call_id = %s",
                (req.run_id, req.tool_call_id),
            )
            row = await cur.fetchone()
            assert row is not None
            return UUID(str(row["id"]))

    async def run_status(self, sec: SecurityContext, run_id: UUID) -> RunStatus | None:
        async with self.tenant(sec) as conn:
            cur = await conn.execute("SELECT status FROM task_executions WHERE id = %s", (run_id,))
            row = await cur.fetchone()
        return RunStatus(row["status"]) if row else None

    # ------------------------------------------------------ configuração

    async def load_snapshot(self, sec: SecurityContext, version_id: UUID) -> dict[str, Any] | None:
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                "SELECT snapshot FROM agent_versions WHERE id = %s", (version_id,)
            )
            row = await cur.fetchone()
        return row["snapshot"] if row else None

    async def load_model(self, sec: SecurityContext, model_id: UUID) -> ModelRow | None:
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                """
                SELECT m.id, m.name, m.enabled, m.input_price_per_mtok, m.output_price_per_mtok,
                       p.id AS provider_id, p.type::text AS provider_type, p.base_url,
                       p.timeout_seconds, p.credential_id
                FROM ai_models m JOIN ai_providers p ON p.id = m.provider_id
                WHERE m.id = %s
                """,
                (model_id,),
            )
            row = await cur.fetchone()
        return ModelRow(**row) if row else None

    async def load_credential(
        self, sec: SecurityContext, credential_id: UUID
    ) -> CredentialRow | None:
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                "SELECT key_id, nonce, ciphertext FROM credentials"
                " WHERE id = %s AND revoked_at IS NULL",
                (credential_id,),
            )
            row = await cur.fetchone()
        return CredentialRow(**row) if row else None

    # ---------------------------------------------------------- conversa

    async def conversation_history(
        self, sec: SecurityContext, conversation_id: UUID, upto_message_id: UUID, limit: int = 200
    ) -> list[MessageRow]:
        """Mensagens de usuário e assistente até a mensagem atual, da mais antiga à mais nova."""
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                """
                SELECT id, conversation_id, role::text AS role, content, run_id, created_at
                FROM messages
                WHERE conversation_id = %s AND id <= %s AND role IN ('user', 'assistant')
                ORDER BY id DESC LIMIT %s
                """,
                (conversation_id, upto_message_id, limit),
            )
            rows = await cur.fetchall()
        return [MessageRow(**r) for r in reversed(rows)]

    async def insert_assistant_message(
        self,
        sec: SecurityContext,
        *,
        conversation_id: UUID,
        run_id: UUID,
        content: str,
        correlation_id: str,
    ) -> MessageRow:
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                """
                INSERT INTO messages (organization_id, owner_user_id, conversation_id, role,
                                      content, run_id, correlation_id)
                VALUES (%s, %s, %s, 'assistant', %s, %s, %s)
                RETURNING id, conversation_id, role::text AS role, content, run_id, created_at
                """,
                (
                    sec.organization_id,
                    sec.owner_user_id,
                    conversation_id,
                    content,
                    run_id,
                    correlation_id,
                ),
            )
            row = await cur.fetchone()
        assert row is not None
        return MessageRow(**row)

    # ------------------------------------------------------------ tarefa

    async def task_input(self, sec: SecurityContext, task_id: UUID) -> str | None:
        async with self.tenant(sec) as conn:
            cur = await conn.execute("SELECT input FROM tasks WHERE id = %s", (task_id,))
            row = await cur.fetchone()
        return row["input"] if row else None

    async def set_task_result(self, sec: SecurityContext, task_id: UUID, result: str) -> None:
        async with self.tenant(sec) as conn:
            await conn.execute("UPDATE tasks SET result = %s WHERE id = %s", (result, task_id))

    # ------------------------------------------------- steps e checkpoint

    async def start_step(
        self,
        sec: SecurityContext,
        run_id: UUID,
        *,
        type: str,
        model: str | None = None,
        tool_name: str | None = None,
    ) -> tuple[UUID, int]:
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                """
                INSERT INTO execution_steps (organization_id, owner_user_id, run_id, seq, type,
                                             status, model, tool_name, started_at)
                VALUES (%s, %s, %s,
                        (SELECT coalesce(max(seq), 0) + 1 FROM execution_steps WHERE run_id = %s),
                        %s, 'running', %s, %s, now())
                RETURNING id, seq
                """,
                (sec.organization_id, sec.owner_user_id, run_id, run_id, type, model, tool_name),
            )
            row = await cur.fetchone()
        assert row is not None
        return row["id"], row["seq"]

    async def finish_step(
        self,
        sec: SecurityContext,
        step_id: UUID,
        status: StepStatus,
        *,
        error_code: str | None = None,
        checkpoint: tuple[UUID, int, dict[str, Any]] | None = None,
        tool: ToolExecution | None = None,
    ) -> None:
        """Fecha o Step e grava checkpoint e tool_execution na mesma transação (12.1)."""
        async with self.tenant(sec) as conn:
            await conn.execute(
                "UPDATE execution_steps SET status = %s, error_code = %s, finished_at = now()"
                " WHERE id = %s",
                (status.value, error_code, step_id),
            )
            if tool is not None:
                await conn.execute(
                    """
                    INSERT INTO tool_executions (organization_id, owner_user_id, run_id, step_id,
                      tool_name, tool_version, arguments_redacted, result_summary, ok,
                      error_code, duration_ms)
                    VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)
                    """,
                    (
                        sec.organization_id,
                        sec.owner_user_id,
                        tool.run_id,
                        step_id,
                        tool.tool_name,
                        tool.tool_version,
                        Jsonb(tool.arguments),
                        tool.summary,
                        tool.ok,
                        tool.error_code,
                        tool.duration_ms,
                    ),
                )
            if checkpoint is not None:
                run_id, seq, state = checkpoint
                await conn.execute(
                    """
                    INSERT INTO checkpoints (organization_id, owner_user_id, run_id, step_seq,
                                             schema_version, state)
                    VALUES (%s, %s, %s, %s, 1, %s)
                    """,
                    (sec.organization_id, sec.owner_user_id, run_id, seq, Jsonb(state)),
                )

    async def fail_open_steps(
        self, sec: SecurityContext, run_id: UUID, code: str
    ) -> list[OpenStep]:
        """Steps que ficaram em 'running' após uma queda do worker (spec, 12.3)."""
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                "UPDATE execution_steps SET status = 'failed', error_code = %s, finished_at = now()"
                " WHERE run_id = %s AND status = 'running' RETURNING type::text AS type, tool_name",
                (code, run_id),
            )
            rows = await cur.fetchall()
        return [OpenStep(**r) for r in rows]

    async def load_checkpoint(self, sec: SecurityContext, run_id: UUID) -> dict[str, Any] | None:
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                "SELECT state FROM checkpoints WHERE run_id = %s ORDER BY step_seq DESC LIMIT 1",
                (run_id,),
            )
            row = await cur.fetchone()
        return row["state"] if row else None

    # ------------------------------------------------------------- consumo

    async def record_usage(
        self,
        sec: SecurityContext,
        *,
        run_id: UUID,
        step_id: UUID,
        agent_id: UUID,
        provider_id: UUID,
        model: str,
        input_tokens: int,
        output_tokens: int,
        cost_usd: Decimal,
        estimated: bool,
    ) -> None:
        async with self.tenant(sec) as conn:
            await conn.execute(
                """
                INSERT INTO usage_records (organization_id, owner_user_id, run_id, step_id,
                  agent_id, provider_id, model, input_tokens, output_tokens, cost_usd, estimated)
                VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)
                """,
                (
                    sec.organization_id,
                    sec.owner_user_id,
                    run_id,
                    step_id,
                    agent_id,
                    provider_id,
                    model,
                    input_tokens,
                    output_tokens,
                    cost_usd,
                    estimated,
                ),
            )
            await conn.execute(
                "UPDATE task_executions SET input_tokens = input_tokens + %s,"
                " output_tokens = output_tokens + %s, cost_usd = cost_usd + %s WHERE id = %s",
                (input_tokens, output_tokens, cost_usd, run_id),
            )

    async def org_month_spend(self, sec: SecurityContext) -> tuple[Decimal | None, Decimal]:
        """Limite mensal e gasto do mês (UTC) da organização inteira."""
        async with self.tenant(sec) as conn:
            cur = await conn.execute("SELECT budget, spent FROM org_month_spend()")
            row = await cur.fetchone()
        if row is None:
            return None, Decimal(0)
        return row["budget"], row["spent"]

    # ------------------------------------------------------------ memórias

    async def search_memories(
        self,
        sec: SecurityContext,
        *,
        agent_id: UUID,
        vector: str,
        limit: int,
        min_score: float,
    ) -> list[MemoryHit]:
        """Memórias do usuário e do agente; o filtro de dono vem antes da similaridade."""
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                """
                SELECT id, content, source, created_at, score FROM (
                  SELECT id, content, source, created_at,
                         1 - (embedding <=> %(v)s::vector) AS score
                  FROM memories
                  WHERE organization_id = %(org)s AND owner_user_id = %(user)s
                    AND (agent_id IS NULL OR agent_id = %(agent)s)
                    AND embedding IS NOT NULL
                    AND (expires_at IS NULL OR expires_at > now())
                  ORDER BY embedding <=> %(v)s::vector
                  LIMIT %(limit)s
                ) m WHERE score >= %(min)s
                """,
                {
                    "v": vector,
                    "org": sec.organization_id,
                    "user": sec.owner_user_id,
                    "agent": agent_id,
                    "limit": limit,
                    "min": min_score,
                },
            )
            rows = await cur.fetchall()
        return [MemoryHit(**r) for r in rows]

    async def save_memory(
        self,
        sec: SecurityContext,
        *,
        agent_id: UUID,
        content: str,
        content_hash: bytes,
        vector: str,
        embedding_model: str,
        source: str,
    ) -> bool:
        """Grava; False se o mesmo conteúdo já existia no escopo (reexecução segura)."""
        async with self.tenant(sec) as conn:
            cur = await conn.execute(
                """
                INSERT INTO memories (organization_id, owner_user_id, agent_id, type, content,
                  content_hash, embedding, embedding_model, source, confidence, sensitivity)
                VALUES (%s, %s, %s, 'semantic', %s, %s, %s::vector, %s, %s, 0.8, 'internal')
                ON CONFLICT DO NOTHING RETURNING id
                """,
                (
                    sec.organization_id,
                    sec.owner_user_id,
                    agent_id,
                    content,
                    content_hash,
                    vector,
                    embedding_model,
                    source,
                ),
            )
            return await cur.fetchone() is not None

    # ----------------------------------------------------------- auditoria

    async def audit(
        self,
        sec: SecurityContext,
        *,
        action: str,
        resource_type: str,
        resource_id: UUID | None,
        outcome: str,
        actor_id: UUID | None,
        correlation_id: str | None,
        metadata: dict[str, Any] | None = None,
    ) -> None:
        async with self.tenant(sec) as conn:
            await conn.execute(
                """
                INSERT INTO audit_logs (organization_id, actor_user_id, actor_type, actor_id,
                  action, resource_type, resource_id, outcome, metadata, correlation_id)
                VALUES (%s, %s, 'agent', %s, %s, %s, %s, %s, %s, %s)
                """,
                (
                    sec.organization_id,
                    sec.owner_user_id,
                    str(actor_id) if actor_id else None,
                    action,
                    resource_type,
                    str(resource_id) if resource_id else None,
                    outcome,
                    Jsonb(metadata or {}),
                    correlation_id,
                ),
            )
