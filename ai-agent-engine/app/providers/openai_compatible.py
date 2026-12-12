"""Adaptador para APIs compatíveis com OpenAI (/v1/chat/completions)."""

import json
from collections.abc import AsyncIterator
from typing import Any

import httpx

from app.contracts import ChatRequest, FinishReason, ProviderError, StreamChunk, Usage
from app.providers.base import ByteBudget, ProviderConfig, network_error, raise_for_status

_FINISH = {
    "stop": FinishReason.STOP,
    "length": FinishReason.LENGTH,
    "tool_calls": FinishReason.TOOL_CALLS,
    "function_call": FinishReason.TOOL_CALLS,
    "content_filter": FinishReason.CONTENT_FILTER,
}


class OpenAICompatible:
    provider_type = "openai_compatible"

    def __init__(self, config: ProviderConfig, client: httpx.AsyncClient) -> None:
        self._config = config
        self._client = client

    def _body(self, request: ChatRequest) -> dict[str, Any]:
        body: dict[str, Any] = {
            "model": request.model,
            "messages": [
                {"role": m.role.value, "content": m.content or ""} for m in request.messages
            ],
            "stream": True,
            "stream_options": {"include_usage": True},
        }
        p = request.params
        if p.temperature is not None:
            body["temperature"] = p.temperature
        if p.top_p is not None:
            body["top_p"] = p.top_p
        if p.max_output_tokens is not None:
            body["max_tokens"] = p.max_output_tokens
        if p.stop:
            body["stop"] = p.stop
        return body

    async def stream(self, request: ChatRequest) -> AsyncIterator[StreamChunk]:
        headers = {"Accept": "text/event-stream"}
        if self._config.api_key:
            headers["Authorization"] = f"Bearer {self._config.api_key}"
        url = self._config.base_url.rstrip("/") + "/chat/completions"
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
                    if not line.startswith("data:"):
                        continue
                    data = line[5:].strip()
                    if data == "[DONE]":
                        break
                    chunk = _parse(data)
                    if chunk is not None:
                        yield chunk
        except httpx.HTTPError as exc:
            raise network_error(exc) from exc


def _parse(data: str) -> StreamChunk | None:
    try:
        event = json.loads(data)
    except json.JSONDecodeError as exc:
        raise ProviderError("resposta inválida do provedor") from exc
    if not isinstance(event, dict):
        return None
    if "error" in event:
        raise ProviderError("o provedor interrompeu a resposta com erro")
    usage = None
    if isinstance(event.get("usage"), dict):
        u = event["usage"]
        usage = Usage(
            input_tokens=int(u.get("prompt_tokens") or 0),
            output_tokens=int(u.get("completion_tokens") or 0),
        )
    text = None
    finish = None
    choices = event.get("choices") or []
    if choices and isinstance(choices[0], dict):
        choice = choices[0]
        delta = choice.get("delta") or {}
        if isinstance(delta, dict) and isinstance(delta.get("content"), str):
            text = delta["content"] or None
        reason = choice.get("finish_reason")
        if isinstance(reason, str):
            finish = _FINISH.get(reason, FinishReason.STOP)
    if text is None and finish is None and usage is None:
        return None
    return StreamChunk(delta_text=text, finish_reason=finish, usage=usage)
