"""Provedor falso compatível com OpenAI, para testes e desenvolvimento local.

O comportamento vem do nome do modelo:
- `fake-echo`: responde "Você disse: <última mensagem>" em pedaços.
- `fake-slow`: igual, com 0,3 s entre pedaços (para testar Parar e retomada).
- `fake-length`: corta com finish_reason "length" e conclui na continuação.
- `fake-no-usage`: não informa `usage`.
- `fake-500`: sempre 500. `fake-429`: sempre 429 com Retry-After: 0.
- `fake-mid-error`: emite texto e depois interrompe com erro.

Rodar à mão: `uv run python -m tests.fake_llm --port 8099` e cadastrar o
provedor com base_url http://<host>:8099/v1 (o host:porta precisa estar em
PROVIDER_ALLOWED_HOSTS).
"""

import argparse
import asyncio
import json
from collections.abc import AsyncIterator
from typing import Any

from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse, Response, StreamingResponse

app = FastAPI()
# Registro das requisições recebidas, para os testes conferirem o que chegou.
received: list[dict[str, Any]] = []


@app.get("/v1/models")
async def models() -> dict[str, Any]:
    names = [
        "fake-echo",
        "fake-slow",
        "fake-very-slow",
        "fake-length",
        "fake-no-usage",
        "fake-500",
        "fake-429",
    ]
    return {"data": [{"id": n, "object": "model"} for n in names]}


def _event(payload: dict[str, Any]) -> bytes:
    return f"data: {json.dumps(payload)}\n\n".encode()


def _delta(text: str) -> bytes:
    return _event({"choices": [{"index": 0, "delta": {"content": text}, "finish_reason": None}]})


def _finish(reason: str) -> bytes:
    return _event({"choices": [{"index": 0, "delta": {}, "finish_reason": reason}]})


@app.post("/v1/chat/completions")
async def chat(request: Request) -> Response:
    body = await request.json()
    received.append({"body": body, "authorization": request.headers.get("authorization")})
    model = body.get("model", "")
    if model == "fake-500":
        return JSONResponse({"error": {"message": "falha"}}, status_code=500)
    if model == "fake-429":
        return JSONResponse(
            {"error": {"message": "limite"}}, status_code=429, headers={"Retry-After": "0"}
        )
    messages = body.get("messages", [])
    last = messages[-1]["content"] if messages else ""
    continuing = model == "fake-length" and any(m["role"] == "assistant" for m in messages[-2:])

    async def gen() -> AsyncIterator[bytes]:
        if model == "fake-length":
            parts = ["fim."] if continuing else ["Começo ", "cortado"]
            reason = "stop" if continuing else "length"
        elif model == "fake-very-slow":  # ~15 s: dá tempo de parar ou derrubar o engine
            parts = [f"parte {i}. " for i in range(1, 31)]
            reason = "stop"
        else:
            parts = ["Você ", "disse: ", last]
            reason = "stop"
        delay = {"fake-slow": 0.3, "fake-very-slow": 0.5}.get(model, 0.01)
        for part in parts:
            yield _delta(part)
            await asyncio.sleep(delay)
        if model == "fake-mid-error":
            yield _event({"error": {"message": "caiu no meio"}})
            return
        yield _finish(reason)
        if model != "fake-no-usage":
            prompt = sum(len(m.get("content", "")) for m in messages) // 4
            out = sum(len(p) for p in parts) // 4
            yield _event(
                {"choices": [], "usage": {"prompt_tokens": prompt, "completion_tokens": out}}
            )
        yield b"data: [DONE]\n\n"

    return StreamingResponse(gen(), media_type="text/event-stream")


if __name__ == "__main__":
    import uvicorn

    parser = argparse.ArgumentParser()
    parser.add_argument("--host", default="0.0.0.0")  # noqa: S104 (só desenvolvimento)
    parser.add_argument("--port", type=int, default=8099)
    args = parser.parse_args()
    uvicorn.run(app, host=args.host, port=args.port)
