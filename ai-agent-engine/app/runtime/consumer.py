"""Consumidor dos comandos Go → engine (spec, seções 4.1 e 12.4).

Valida o comando e o context token, deduplica por command_id e entrega o Run
ao worker. A mensagem é confirmada assim que o Run começa: se o processo
cair no meio, o dispatcher do Go republica o comando (lease vencido) e outro
worker retoma do checkpoint.
"""

import asyncio
import json
import logging
from typing import Any

import aio_pika
from aio_pika.abc import AbstractIncomingMessage, AbstractRobustConnection
from pydantic import ValidationError

from app.contracts import SecurityContext
from app.runtime.commands import RunStartCommand
from app.runtime.worker import RunWorker
from app.security.contexttoken import ContextTokenVerifier, InvalidContextToken
from app.store import Store

log = logging.getLogger(__name__)

EXCHANGE = "engine.commands"
QUEUE = "engine.commands"
ROUTING_KEY = "run.start"


class CommandConsumer:
    def __init__(
        self,
        *,
        url: str,
        store: Store,
        verifier: ContextTokenVerifier,
        worker: RunWorker,
        max_concurrent: int,
        exchange: str = EXCHANGE,
        queue: str = QUEUE,
    ) -> None:
        self._url = url
        self._exchange_name = exchange
        self._queue_name = queue
        self._store = store
        self._verifier = verifier
        self._worker = worker
        self._slots = asyncio.Semaphore(max_concurrent)
        self._max = max_concurrent
        self._tasks: set[asyncio.Task[None]] = set()
        self._connection: AbstractRobustConnection | None = None

    @property
    def connected(self) -> bool:
        return self._connection is not None and not self._connection.is_closed

    async def start(self) -> None:
        self._connection = await aio_pika.connect_robust(self._url)
        channel = await self._connection.channel()
        await channel.set_qos(prefetch_count=self._max)
        exchange = await channel.declare_exchange(
            self._exchange_name, aio_pika.ExchangeType.DIRECT, durable=True
        )
        queue = await channel.declare_queue(self._queue_name, durable=True)
        await queue.bind(exchange, routing_key=ROUTING_KEY)
        await queue.consume(self._on_message)

    async def stop(self) -> None:
        for task in list(self._tasks):
            task.cancel()
        await asyncio.gather(*self._tasks, return_exceptions=True)
        if self._connection is not None:
            await self._connection.close()

    async def _on_message(self, message: AbstractIncomingMessage) -> None:
        try:
            cmd = RunStartCommand.model_validate(json.loads(message.body))
        except ValueError, ValidationError:
            log.warning("comando inválido descartado", extra={"message_id": message.message_id})
            await message.reject(requeue=False)
            return
        try:
            ctx = self._verifier.verify(
                cmd.context_token, run_id=cmd.run_id, agent_version_id=cmd.agent_version_id
            )
        except InvalidContextToken:
            log.warning("context token recusado", extra={"run_id": str(cmd.run_id)})
            await message.reject(requeue=False)
            return
        if not await self._store.mark_command(cmd.command_id):
            await message.ack()  # reentrega de um comando já aceito
            return
        await self._slots.acquire()
        task = asyncio.create_task(self._run(cmd, ctx.security))
        self._tasks.add(task)
        task.add_done_callback(self._tasks.discard)
        await message.ack()

    async def _run(self, cmd: RunStartCommand, sec: SecurityContext) -> None:
        try:
            await self._worker.execute(cmd, sec)
        except asyncio.CancelledError:
            raise
        except Exception:
            log.exception("falha ao executar run", extra={"run_id": str(cmd.run_id)})
        finally:
            self._slots.release()

    def stats(self) -> dict[str, Any]:
        return {"running": len(self._tasks), "connected": self.connected}
