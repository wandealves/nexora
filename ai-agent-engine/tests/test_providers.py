import json
from collections.abc import AsyncIterator, Callable

import httpx
import pytest

from app.contracts import (
    ChatMessage,
    ChatRequest,
    ContextWindowExceeded,
    FinishReason,
    GenerationParams,
    ProviderAuthError,
    ProviderBadRequest,
    ProviderError,
    ProviderRateLimited,
    ProviderUnavailable,
    RiskLevel,
    Role,
    StreamChunk,
    ToolCallRequest,
    ToolDefinition,
)
from app.providers import ProviderConfig, make_provider, stream_with_retry
from app.providers.base import INVALID_ARGUMENTS_KEY, ResponseTooLarge

REQ = ChatRequest(
    model="m",
    messages=[
        ChatMessage(role=Role.SYSTEM, content="sys"),
        ChatMessage(role=Role.USER, content="oi"),
    ],
    params=GenerationParams(temperature=0.2, max_output_tokens=50),
    timeout_seconds=5,
)

type Handler = Callable[[httpx.Request], httpx.Response]


def _provider(kind: str, handler: Handler, api_key: str | None = "sk-x"):  # type: ignore[no-untyped-def]
    client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
    base = "https://p.exemplo.com/v1" if kind == "openai_compatible" else "http://ollama:11434"
    return make_provider(ProviderConfig(kind, base, api_key, 5), client)  # type: ignore[arg-type]


async def _fragments(parts: list[bytes]) -> AsyncIterator[bytes]:
    for p in parts:
        yield p


async def _collect(it: AsyncIterator[StreamChunk]) -> list[StreamChunk]:
    return [c async for c in it]


def _sse(*events: dict[str, object] | str) -> bytes:
    out = b""
    for e in events:
        out += b"data: " + (e.encode() if isinstance(e, str) else json.dumps(e).encode()) + b"\n\n"
    return out


async def test_openai_streams_fragmented_text_finish_and_usage() -> None:
    seen: list[httpx.Request] = []
    raw = _sse(
        {"choices": [{"delta": {"role": "assistant"}, "finish_reason": None}]},
        {"choices": [{"delta": {"content": "Olá"}, "finish_reason": None}]},
        {"choices": [{"delta": {"content": ", mundo"}, "finish_reason": "stop"}]},
        {"choices": [], "usage": {"prompt_tokens": 12, "completion_tokens": 3}},
        "[DONE]",
    )

    def handler(req: httpx.Request) -> httpx.Response:
        seen.append(req)
        # Quebra os bytes em pedaços que cortam linhas no meio.
        parts = [raw[i : i + 7] for i in range(0, len(raw), 7)]
        return httpx.Response(200, content=_fragments(parts))

    chunks = await _collect(_provider("openai_compatible", handler).stream(REQ))
    assert "".join(c.delta_text or "" for c in chunks) == "Olá, mundo"
    assert [c.finish_reason for c in chunks if c.finish_reason] == [FinishReason.STOP]
    usage = next(c.usage for c in chunks if c.usage)
    assert (usage.input_tokens, usage.output_tokens, usage.estimated) == (12, 3, False)
    req = seen[0]
    assert str(req.url) == "https://p.exemplo.com/v1/chat/completions"
    assert req.headers["authorization"] == "Bearer sk-x"
    body = json.loads(req.content)
    assert body["stream"] is True and body["max_tokens"] == 50 and body["temperature"] == 0.2
    assert body["messages"] == [
        {"role": "system", "content": "sys"},
        {"role": "user", "content": "oi"},
    ]


async def test_openai_without_api_key_sends_no_authorization() -> None:
    seen: list[httpx.Request] = []

    def handler(req: httpx.Request) -> httpx.Response:
        seen.append(req)
        return httpx.Response(200, content=_sse("[DONE]"))

    await _collect(_provider("openai_compatible", handler, api_key=None).stream(REQ))
    assert "authorization" not in seen[0].headers


@pytest.mark.parametrize(
    ("status", "body", "headers", "error"),
    [
        (401, b"{}", {}, ProviderAuthError),
        (403, b"{}", {}, ProviderAuthError),
        (429, b"{}", {"Retry-After": "7"}, ProviderRateLimited),
        (500, b"{}", {}, ProviderUnavailable),
        (503, b"{}", {}, ProviderUnavailable),
        (400, b'{"error":{"code":"context_length_exceeded"}}', {}, ContextWindowExceeded),
        (400, b'{"error":"bad"}', {}, ProviderBadRequest),
        (404, b"{}", {}, ProviderBadRequest),
    ],
)
async def test_openai_maps_http_errors(
    status: int, body: bytes, headers: dict[str, str], error: type[Exception]
) -> None:
    provider = _provider(
        "openai_compatible", lambda _: httpx.Response(status, content=body, headers=headers)
    )
    with pytest.raises(error) as info:
        await _collect(provider.stream(REQ))
    if isinstance(info.value, ProviderRateLimited):
        assert info.value.retry_after_seconds == 7


async def test_network_failure_is_retryable() -> None:
    def handler(req: httpx.Request) -> httpx.Response:
        raise httpx.ConnectError("recusado", request=req)

    with pytest.raises(ProviderUnavailable):
        await _collect(_provider("openai_compatible", handler).stream(REQ))


async def test_error_event_mid_stream() -> None:
    raw = _sse({"choices": [{"delta": {"content": "a"}}]}, {"error": {"message": "x"}})
    with pytest.raises(ProviderError):
        await _collect(
            _provider("openai_compatible", lambda _: httpx.Response(200, content=raw)).stream(REQ)
        )


async def test_response_size_is_limited(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr("app.providers.base.MAX_RESPONSE_BYTES", 100)
    events: list[dict[str, object] | str] = [{"choices": [{"delta": {"content": "x" * 50}}]}] * 5
    raw = _sse(*events)
    with pytest.raises(ResponseTooLarge):
        await _collect(
            _provider("openai_compatible", lambda _: httpx.Response(200, content=raw)).stream(REQ)
        )


async def test_ollama_ndjson_with_usage_and_length() -> None:
    seen: list[httpx.Request] = []
    lines = [
        {"message": {"role": "assistant", "content": "Oi"}, "done": False},
        {"message": {"role": "assistant", "content": "!"}, "done": False},
        {
            "message": {"content": ""},
            "done": True,
            "done_reason": "length",
            "prompt_eval_count": 20,
            "eval_count": 2,
        },
    ]
    raw = b"".join(json.dumps(line).encode() + b"\n" for line in lines)

    def handler(req: httpx.Request) -> httpx.Response:
        seen.append(req)
        return httpx.Response(200, content=raw)

    chunks = await _collect(_provider("ollama", handler, api_key=None).stream(REQ))
    assert "".join(c.delta_text or "" for c in chunks) == "Oi!"
    last = chunks[-1]
    assert last.finish_reason == FinishReason.LENGTH
    assert last.usage is not None and (last.usage.input_tokens, last.usage.output_tokens) == (20, 2)
    assert str(seen[0].url) == "http://ollama:11434/api/chat"
    body = json.loads(seen[0].content)
    assert body["options"] == {"temperature": 0.2, "num_predict": 50}


async def test_ollama_missing_counts_marks_usage_estimated() -> None:
    raw = json.dumps({"message": {"content": "x"}, "done": True}).encode() + b"\n"
    chunks = await _collect(
        _provider("ollama", lambda _: httpx.Response(200, content=raw)).stream(REQ)
    )
    assert chunks[-1].usage is not None and chunks[-1].usage.estimated


# ------------------------------------------------------------------- retry


class _Scripted:
    """Falha nas primeiras tentativas conforme o roteiro e depois responde."""

    def __init__(self, failures: list[Exception], emit_before_error: bool = False) -> None:
        self.failures = failures
        self.calls = 0
        self.emit_before_error = emit_before_error

    async def stream(self, request: ChatRequest) -> AsyncIterator[StreamChunk]:
        self.calls += 1
        if self.failures:
            if self.emit_before_error:
                yield StreamChunk(delta_text="parcial")
            raise self.failures.pop(0)
        yield StreamChunk(delta_text="ok", finish_reason=FinishReason.STOP)


async def test_retry_until_success_with_backoff_and_retry_after() -> None:
    sleeps: list[float] = []

    async def sleep(s: float) -> None:
        sleeps.append(s)

    p = _Scripted([ProviderUnavailable(), ProviderRateLimited(retry_after_seconds=3)])
    chunks = await _collect(stream_with_retry(p, REQ, sleep=sleep))
    assert [c.delta_text for c in chunks] == ["ok"]
    assert p.calls == 3
    assert 0.5 <= sleeps[0] <= 1.0 and sleeps[1] == 3


async def test_retry_gives_up_after_max_attempts() -> None:
    async def sleep(_: float) -> None:
        return None

    p = _Scripted([ProviderUnavailable(), ProviderUnavailable(), ProviderUnavailable()])
    with pytest.raises(ProviderUnavailable):
        await _collect(stream_with_retry(p, REQ, sleep=sleep))
    assert p.calls == 3


async def test_no_retry_for_non_retryable_or_after_text() -> None:
    async def sleep(_: float) -> None:
        raise AssertionError("não deveria esperar")

    auth = _Scripted([ProviderAuthError()])
    with pytest.raises(ProviderAuthError):
        await _collect(stream_with_retry(auth, REQ, sleep=sleep))
    assert auth.calls == 1

    mid = _Scripted([ProviderUnavailable()], emit_before_error=True)
    with pytest.raises(ProviderUnavailable):
        await _collect(stream_with_retry(mid, REQ, sleep=sleep))
    assert mid.calls == 1


# ------------------------------------------------------------ ferramentas

TOOL = ToolDefinition(
    name="current_time",
    version="1",
    description="Hora atual",
    input_schema={"type": "object", "properties": {"timezone": {"type": "string"}}},
    risk=RiskLevel.READ,
    idempotent=True,
)
TOOL_REQ = ChatRequest(
    model="m",
    messages=[
        ChatMessage(role=Role.USER, content="que horas são?"),
        ChatMessage(
            role=Role.ASSISTANT,
            content=None,
            tool_calls=[
                ToolCallRequest(id="c0", name="current_time", arguments={"timezone": "UTC"})
            ],
        ),
        ChatMessage(role=Role.TOOL, content="10h", tool_call_id="c0", name="current_time"),
    ],
    tools=[TOOL],
    timeout_seconds=5,
)


async def test_openai_assembles_fragmented_tool_calls() -> None:
    seen: list[httpx.Request] = []
    raw = _sse(
        {"choices": [{"delta": {"content": "Vou ver."}, "finish_reason": None}]},
        {
            "choices": [
                {
                    "delta": {
                        "tool_calls": [
                            {
                                "index": 0,
                                "id": "call_a",
                                "type": "function",
                                "function": {"name": "current_", "arguments": '{"time'},
                            }
                        ]
                    }
                }
            ]
        },
        {
            "choices": [
                {
                    "delta": {
                        "tool_calls": [
                            {
                                "index": 0,
                                "function": {"name": "time", "arguments": 'zone": "UTC"}'},
                            },
                            {"index": 1, "id": "call_b", "function": {"name": "current_time"}},
                        ]
                    }
                }
            ]
        },
        {"choices": [{"delta": {}, "finish_reason": "tool_calls"}]},
        {"choices": [], "usage": {"prompt_tokens": 9, "completion_tokens": 4}},
        "[DONE]",
    )

    def handler(req: httpx.Request) -> httpx.Response:
        seen.append(req)
        return httpx.Response(200, content=raw)

    chunks = await _collect(_provider("openai_compatible", handler).stream(TOOL_REQ))
    calls = [c for chunk in chunks for c in chunk.tool_calls or []]
    assert [(c.id, c.name, c.arguments) for c in calls] == [
        ("call_a", "current_time", {"timezone": "UTC"}),
        ("call_b", "current_time", {}),
    ]
    # As chamadas vêm depois do texto e do uso.
    assert chunks[-1].tool_calls and chunks[0].delta_text == "Vou ver."
    assert any(c.finish_reason == FinishReason.TOOL_CALLS for c in chunks)

    body = json.loads(seen[0].content)
    assert body["tools"] == [
        {
            "type": "function",
            "function": {
                "name": "current_time",
                "description": "Hora atual",
                "parameters": TOOL.input_schema,
            },
        }
    ]
    assistant, tool = body["messages"][1], body["messages"][2]
    assert assistant["content"] is None
    assert assistant["tool_calls"][0]["function"] == {
        "name": "current_time",
        "arguments": '{"timezone": "UTC"}',
    }
    assert tool == {"role": "tool", "tool_call_id": "c0", "content": "10h"}


async def test_openai_invalid_tool_arguments_become_rejectable() -> None:
    raw = _sse(
        {
            "choices": [
                {
                    "delta": {
                        "tool_calls": [
                            {"index": 0, "id": "x", "function": {"name": "t", "arguments": "{nao"}}
                        ]
                    },
                    "finish_reason": "tool_calls",
                }
            ]
        },
        "[DONE]",
    )
    chunks = await _collect(
        _provider("openai_compatible", lambda r: httpx.Response(200, content=raw)).stream(REQ)
    )
    call = chunks[-1].tool_calls[0]  # type: ignore[index]
    assert INVALID_ARGUMENTS_KEY in call.arguments


async def test_ollama_tool_calls_and_tool_messages() -> None:
    seen: list[httpx.Request] = []
    lines = [
        {"message": {"role": "assistant", "content": "", "tool_calls": [
            {"function": {"name": "current_time", "arguments": {"timezone": "UTC"}}}
        ]}, "done": False},
        {"message": {"content": ""}, "done": True, "done_reason": "stop",
         "prompt_eval_count": 7, "eval_count": 2},
    ]  # fmt: skip
    raw = b"".join(json.dumps(line).encode() + b"\n" for line in lines)

    def handler(req: httpx.Request) -> httpx.Response:
        seen.append(req)
        return httpx.Response(200, content=raw)

    chunks = await _collect(_provider("ollama", handler).stream(TOOL_REQ))
    calls = chunks[-1].tool_calls
    assert calls is not None
    assert (calls[0].id, calls[0].name, calls[0].arguments) == (
        "call_0",
        "current_time",
        {"timezone": "UTC"},
    )
    body = json.loads(seen[0].content)
    assert body["tools"][0]["function"]["name"] == "current_time"
    assert body["messages"][1]["tool_calls"] == [
        {"function": {"name": "current_time", "arguments": {"timezone": "UTC"}}}
    ]
    assert body["messages"][2] == {"role": "tool", "content": "10h", "tool_name": "current_time"}
