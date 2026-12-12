"""Eventos da execução para o Go (spec, seção 4.4, com o ajuste da fatia 4).

Todos os eventos de uma conversa vão para o Redis Stream `conv:{id}:events`,
lido pelo SSE do Go. O stream é de curta duração; a fonte durável é o
Postgres (mensagens e task_executions).
"""

import json
from datetime import UTC, datetime
from typing import Any
from uuid import UUID, uuid4

from redis.asyncio import Redis


def stream_key(conversation_id: UUID) -> str:
    return f"conv:{conversation_id}:events"


class EventPublisher:
    def __init__(self, redis: Redis, *, maxlen: int, ttl_seconds: int) -> None:
        self._redis = redis
        self._maxlen = maxlen
        self._ttl = ttl_seconds

    async def publish(
        self, *, conversation_id: UUID, run_id: UUID, type: str, data: dict[str, Any]
    ) -> None:
        # seq por Run, guardado no Redis para continuar crescendo após uma retomada.
        seq_key = f"run:{run_id}:seq"
        seq = int(await self._redis.incr(seq_key))
        envelope = {
            "event_id": str(uuid4()),
            "type": type,
            "run_id": str(run_id),
            "seq": seq,
            "occurred_at": datetime.now(UTC).isoformat(),
            "data": data,
        }
        key = stream_key(conversation_id)
        async with self._redis.pipeline(transaction=False) as pipe:
            pipe.expire(seq_key, self._ttl)
            pipe.xadd(
                key,
                {"type": type, "event": json.dumps(envelope, default=str)},
                maxlen=self._maxlen,
                approximate=True,
            )
            pipe.expire(key, self._ttl)
            await pipe.execute()
