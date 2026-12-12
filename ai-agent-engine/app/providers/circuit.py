"""Circuit breaker por provedor, compartilhado entre workers (spec, 8.2).

Falhas seguidas de indisponibilidade (já depois das tentativas do retry)
abrem o circuito por um tempo; enquanto aberto, a chamada falha na hora com
ProviderUnavailable, o que aciona o modelo reserva quando houver. Um sucesso
zera a contagem.
"""

from uuid import UUID

from redis.asyncio import Redis

from app.contracts import ProviderUnavailable

_RECORD_FAILURE = """
local n = redis.call('INCR', KEYS[1])
redis.call('EXPIRE', KEYS[1], ARGV[2])
if n >= tonumber(ARGV[1]) then
  redis.call('SET', KEYS[2], '1', 'EX', ARGV[3])
  redis.call('DEL', KEYS[1])
  return 1
end
return 0
"""


class CircuitBreaker:
    def __init__(
        self,
        redis: Redis,
        *,
        threshold: int = 5,
        window_seconds: int = 60,
        open_seconds: int = 30,
    ) -> None:
        self._redis = redis
        self._threshold = threshold
        self._window = window_seconds
        self._open = open_seconds
        self._script = redis.register_script(_RECORD_FAILURE)

    @staticmethod
    def _keys(provider_id: UUID) -> tuple[str, str]:
        return f"cb:provider:{provider_id}:fails", f"cb:provider:{provider_id}:open"

    async def check(self, provider_id: UUID) -> None:
        if await self._redis.exists(self._keys(provider_id)[1]):
            raise ProviderUnavailable("o provedor está instável; tente de novo em instantes")

    async def failure(self, provider_id: UUID) -> bool:
        """Registra uma falha; True se o circuito abriu agora."""
        opened = await self._script(
            keys=list(self._keys(provider_id)),
            args=[self._threshold, self._window, self._open],
        )
        return bool(opened)

    async def success(self, provider_id: UUID) -> None:
        await self._redis.delete(self._keys(provider_id)[0])
