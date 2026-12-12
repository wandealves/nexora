"""Adaptador para o Ollama nativo (/api/chat, NDJSON)."""

import json
from collections.abc import AsyncIterator
from typing import Any

import httpx

from app.contracts import (
    ChatMessage,
    ChatRequest,
    FinishReason,
    ProviderError,
    Role,
    StreamChunk,
    ToolCallRequest,
    Usage,
)
from app.providers.base import (
    ByteBudget,
    ProviderConfig,
    network_error,
    parse_arguments,
    raise_for_status,
    tool_schema,
)

MAX_TOOL_CALLS = 32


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
        body: dict[str, Any] = {
            "model": request.model,
            "messages": [_message(m) for m in request.messages],
            "stream": True,
            "options": options,
        }
        if request.tools:
            body["tools"] = [
                {"type": "function", "function": tool_schema(t)} for t in request.tools
            ]
        return body

    async def stream(self, request: ChatRequest) -> AsyncIterator[StreamChunk]:
        headers = {"Accept": "application/x-ndjson"}
        if self._config.api_key:
            headers["Authorization"] = f"Bearer {self._config.api_key}"
        url = self._config.base_url.rstrip("/") + "/api/chat"
        budget = ByteBudget()
        calls: list[ToolCallRequest] = []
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
                    chunk, done, new_calls = _parse(line)
                    for raw in new_calls:
                        if len(calls) >= MAX_TOOL_CALLS:
                            raise ProviderError("chamadas de ferramenta demais")
                        calls.append(_tool_call(raw, len(calls)))
                    if chunk is not None:
                        yield chunk
                    if done:
                        break
        except httpx.HTTPError as exc:
            raise network_error(exc) from exc
        if calls:
            yield StreamChunk(tool_calls=calls)


def _message(m: ChatMessage) -> dict[str, Any]:
    out: dict[str, Any] = {"role": m.role.value, "content": m.content or ""}
    if m.role == Role.TOOL and m.name:
        out["tool_name"] = m.name
    if m.role == Role.ASSISTANT and m.tool_calls:
        out["tool_calls"] = [
            {"function": {"name": c.name, "arguments": c.arguments}} for c in m.tool_calls
        ]
    return out


def _tool_call(raw: Any, index: int) -> ToolCallRequest:
    fn = raw.get("function") if isinstance(raw, dict) else None
    if not isinstance(fn, dict) or not isinstance(fn.get("name"), str):
        raise ProviderError("chamada de ferramenta inválida do provedor")
    call_id = raw.get("id") if isinstance(raw.get("id"), str) and raw.get("id") else None
    return ToolCallRequest(
        id=call_id or f"call_{index}",
        name=fn["name"],
        arguments=parse_arguments(fn.get("arguments")),
    )


def _parse(line: str) -> tuple[StreamChunk | None, bool, list[Any]]:
    try:
        event = json.loads(line)
    except json.JSONDecodeError as exc:
        raise ProviderError("resposta inválida do provedor") from exc
    if not isinstance(event, dict):
        return None, False, []
    if event.get("error"):
        raise ProviderError("o provedor interrompeu a resposta com erro")
    message = event.get("message") or {}
    text = message.get("content") if isinstance(message, dict) else None
    calls = message.get("tool_calls") if isinstance(message, dict) else None
    calls = calls if isinstance(calls, list) else []
    if not event.get("done"):
        return (StreamChunk(delta_text=text) if text else None), False, calls
    reason = FinishReason.LENGTH if event.get("done_reason") == "length" else FinishReason.STOP
    usage = Usage(
        input_tokens=int(event.get("prompt_eval_count") or 0),
        output_tokens=int(event.get("eval_count") or 0),
        estimated=not ("prompt_eval_count" in event and "eval_count" in event),
    )
    return StreamChunk(delta_text=text or None, finish_reason=reason, usage=usage), True, calls
