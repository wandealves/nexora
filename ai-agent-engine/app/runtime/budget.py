"""Limite mensal de gasto da organização (spec, 13.1, com o ajuste da fatia 5).

Antes de cada chamada ao modelo, o custo máximo estimado é reservado no
Redis contra o limite do mês (UTC). O gasto já realizado vem do Postgres
(`org_month_spend()`); as reservas em andamento ficam num sorted set com o
prazo de cada uma como score, então a reserva de um worker que caiu expira
sozinha em vez de travar o limite. Depois da chamada, o consumo real vai
para `usage_records` e a reserva é desfeita.
"""

import time
import uuid
from datetime import UTC, datetime
from decimal import Decimal

from redis.asyncio import Redis

from app.contracts import OrgBudgetExceeded

MICRO = Decimal(1_000_000)

# KEYS[1] = conjunto de reservas; ARGV: gasto, valor, limite (micro-dólares),
# agora, prazo da reserva, membro.
_RESERVE = """
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[4])
local reserved = 0
for _, m in ipairs(redis.call('ZRANGE', KEYS[1], 0, -1)) do
  reserved = reserved + tonumber(string.match(m, ':(%d+)$'))
end
if tonumber(ARGV[1]) + reserved + tonumber(ARGV[2]) > tonumber(ARGV[3]) then
  return 0
end
redis.call('ZADD', KEYS[1], ARGV[5], ARGV[6])
redis.call('EXPIRE', KEYS[1], 86400)
return 1
"""


def _micros(value: Decimal) -> int:
    return int((value * MICRO).to_integral_value())


class OrgBudget:
    def __init__(self, redis: Redis) -> None:
        self._redis = redis
        self._script = redis.register_script(_RESERVE)

    @staticmethod
    def key(organization_id: uuid.UUID, now: datetime | None = None) -> str:
        month = (now or datetime.now(UTC)).strftime("%Y%m")
        return f"budget:{organization_id}:{month}:reserved"

    async def reserve(
        self,
        organization_id: uuid.UUID,
        *,
        budget: Decimal,
        spent: Decimal,
        amount: Decimal,
        ttl_seconds: float,
    ) -> str:
        """Reserva `amount`; devolve o identificador para liberar depois."""
        key = self.key(organization_id)
        member = f"{uuid.uuid4().hex}:{_micros(amount)}"
        now = time.time()
        ok = await self._script(
            keys=[key],
            args=[_micros(spent), _micros(amount), _micros(budget), now, now + ttl_seconds, member],
        )
        if not ok:
            raise OrgBudgetExceeded("o limite mensal de gasto da organização foi atingido")
        return f"{key}|{member}"

    async def release(self, reservation: str) -> None:
        key, member = reservation.split("|", 1)
        await self._redis.zrem(key, member)
