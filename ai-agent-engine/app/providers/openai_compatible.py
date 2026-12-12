"""Adaptador para APIs compatíveis com OpenAI (/v1/chat/completions)."""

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

_FINISH = {
    "stop": FinishReason.STOP,
    "length": FinishReason.LENGTH,
    "tool_calls": FinishReason.TOOL_CALLS,
    "function_call": FinishReason.TOOL_CALLS,
    "content_filter": FinishReason.CONTENT_FILTER,
}

# Limites para os fragmentos de tool calls vindos do provedor.
MAX_TOOL_CALLS = 32
MAX_ARGUMENTS_CHARS = 64 * 1024


class OpenAICompatible:
    provider_type = "openai_compatible"

    def __init__(self, config: ProviderConfig, client: httpx.AsyncClient) -> None:
        self._config = config
        self._client = client

    def _body(self, request: ChatRequest) -> dict[str, Any]:
        body: dict[str, Any] = {
            "model": request.model,
            "messages": [_message(m) for m in request.messages],
            "stream": True,
            "stream_options": {"include_usage": True},
        }
        if request.tools:
            body["tools"] = [
                {"type": "function", "function": tool_schema(t)} for t in request.tools
            ]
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
        calls = _ToolCallAccumulator()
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
                    chunk, deltas = _parse(data)
                    calls.add(deltas)
                    if chunk is not None:
                        yield chunk
        except httpx.HTTPError as exc:
            raise network_error(exc) from exc
        # As chamadas só ficam completas no fim do stream (os argumentos
        # chegam em fragmentos, e o uso vem depois do finish_reason).
        if calls:
            yield StreamChunk(tool_calls=calls.build())


def _message(m: ChatMessage) -> dict[str, Any]:
    if m.role == Role.TOOL:
        return {"role": "tool", "tool_call_id": m.tool_call_id or "", "content": m.content or ""}
    out: dict[str, Any] = {"role": m.role.value, "content": m.content or ""}
    if m.role == Role.ASSISTANT and m.tool_calls:
        out["content"] = m.content or None
        out["tool_calls"] = [
            {
                "id": c.id,
                "type": "function",
                "function": {"name": c.name, "arguments": json.dumps(c.arguments)},
            }
            for c in m.tool_calls
        ]
    return out


class _ToolCallAccumulator:
    def __init__(self) -> None:
        self._calls: dict[int, dict[str, str]] = {}

    def __bool__(self) -> bool:
        return bool(self._calls)

    def add(self, deltas: list[Any]) -> None:
        for d in deltas:
            if not isinstance(d, dict):
                continue
            index = d.get("index", 0)
            if not isinstance(index, int) or not 0 <= index < MAX_TOOL_CALLS:
                raise ProviderError("resposta inválida do provedor")
            call = self._calls.setdefault(index, {"id": "", "name": "", "arguments": ""})
            if isinstance(d.get("id"), str):
                call["id"] = d["id"]
            fn = d.get("function") or {}
            if isinstance(fn, dict):
                if isinstance(fn.get("name"), str):
                    call["name"] += fn["name"]
                if isinstance(fn.get("arguments"), str):
                    call["arguments"] += fn["arguments"]
                    if len(call["arguments"]) > MAX_ARGUMENTS_CHARS:
                        raise ProviderError("argumentos de ferramenta grandes demais")

    def build(self) -> list[ToolCallRequest]:
        return [
            ToolCallRequest(
                id=c["id"] or f"call_{i}",
                name=c["name"],
                arguments=parse_arguments(c["arguments"]),
            )
            for i, c in sorted(self._calls.items())
        ]


def _parse(data: str) -> tuple[StreamChunk | None, list[Any]]:
    try:
        event = json.loads(data)
    except json.JSONDecodeError as exc:
        raise ProviderError("resposta inválida do provedor") from exc
    if not isinstance(event, dict):
        return None, []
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
    deltas: list[Any] = []
    choices = event.get("choices") or []
    if choices and isinstance(choices[0], dict):
        choice = choices[0]
        delta = choice.get("delta") or {}
        if isinstance(delta, dict):
            if isinstance(delta.get("content"), str):
                text = delta["content"] or None
            if isinstance(delta.get("tool_calls"), list):
                deltas = delta["tool_calls"]
        reason = choice.get("finish_reason")
        if isinstance(reason, str):
            finish = _FINISH.get(reason, FinishReason.STOP)
    if text is None and finish is None and usage is None:
        return None, deltas
    return StreamChunk(delta_text=text, finish_reason=finish, usage=usage), deltas
