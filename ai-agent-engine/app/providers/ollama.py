"""Adaptador para o Ollama nativo (/api/chat, NDJSON)."""

import json
from collections.abc import AsyncIterator
from typing import Any

import httpx

from app.contracts import ChatRequest, FinishReason, ProviderError, StreamChunk, Usage
from app.providers.base import ByteBudget, ProviderConfig, network_error, raise_for_status


class Ollama:
    provider_type = "ollama"

    def __init__(self, config: ProviderConfig, client: httpx.AsyncClient) -> None:
        self._config = config
        self._client = client

    def _body(self, request: ChatRequest) -> dict[str, Any]:
        options: dict[str, Any] = {}
        p = request.params
        if p.temperature is not None:
            options["temperature"] = p.temperature
        if p.top_p is not None:
            options["top_p"] = p.top_p
        if p.max_output_tokens is not None:
            options["num_predict"] = p.max_output_tokens
        if p.stop:
            options["stop"] = p.stop
        return {
            "model": request.model,
            "messages": [
                {"role": m.role.value, "content": m.content or ""} for m in request.messages
            ],
            "stream": True,
            "options": options,
        }

    async def stream(self, request: ChatRequest) -> AsyncIterator[StreamChunk]:
        headers = {"Accept": "application/x-ndjson"}
        if self._config.api_key:
            headers["Authorization"] = f"Bearer {self._config.api_key}"
        url = self._config.base_url.rstrip("/") + "/api/chat"
        budget = ByteBudget()
        try:
            async with self._client.stream(
                "POST",
                url,
                json=self._body(request),
                headers=headers,
                timeout=httpx.Timeout(request.timeout_seconds, connect=5),
            ) as resp:
                await raise_for_status(resp)
                async for line in resp.aiter_lines():
                    budget.take(line)
                    if not line.strip():
                        continue
                    chunk, done = _parse(line)
                    if chunk is not None:
                        yield chunk
                    if done:
                        break
        except httpx.HTTPError as exc:
            raise network_error(exc) from exc


def _parse(line: str) -> tuple[StreamChunk | None, bool]:
    try:
        event = json.loads(line)
    except json.JSONDecodeError as exc:
        raise ProviderError("resposta inválida do provedor") from exc
    if not isinstance(event, dict):
        return None, False
    if event.get("error"):
        raise ProviderError("o provedor interrompeu a resposta com erro")
    message = event.get("message") or {}
    text = message.get("content") if isinstance(message, dict) else None
    if not event.get("done"):
        return (StreamChunk(delta_text=text) if text else None), False
    reason = FinishReason.LENGTH if event.get("done_reason") == "length" else FinishReason.STOP
    usage = Usage(
        input_tokens=int(event.get("prompt_eval_count") or 0),
        output_tokens=int(event.get("eval_count") or 0),
        estimated=not ("prompt_eval_count" in event and "eval_count" in event),
    )
    return StreamChunk(delta_text=text or None, finish_reason=reason, usage=usage), True
