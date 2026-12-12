"""Provedor falso compatível com OpenAI, para testes e desenvolvimento local.

O comportamento vem do nome do modelo:
- `fake-echo`: responde "Você disse: <última mensagem>" em pedaços.
- `fake-slow`: igual, com 0,3 s entre pedaços (para testar Parar e retomada).
- `fake-length`: corta com finish_reason "length" e conclui na continuação.
- `fake-no-usage`: não informa `usage`.
- `fake-500`: sempre 500. `fake-429`: sempre 429 com Retry-After: 0.
- `fake-mid-error`: emite texto e depois interrompe com erro.
- `fake-tools`: usa as ferramentas oferecidas conforme a mensagem ("lembre"
  → memory_save, "lembra"/"memória" → memory_search, "hora" →
  current_time) e responde com o resultado. Também encadeia as ferramentas
  do workspace, uma por passo e nesta ordem: "crie" → fs_write de notas.md,
  "rode" → shell_exec (wc, id, teste de rede, ls /), "apague" → fs_delete.

`POST /api/embed` imita o Ollama com embeddings determinísticos de 1024
dimensões (tests/fake_embeddings.py), para testar memórias sem baixar o
bge-m3.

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

from tests.fake_embeddings import fake_vector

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
        "fake-tools",
    ]
    return {"data": [{"id": n, "object": "model"} for n in names]}


def _event(payload: dict[str, Any]) -> bytes:
    return f"data: {json.dumps(payload)}\n\n".encode()


def _delta(text: str) -> bytes:
    return _event({"choices": [{"index": 0, "delta": {"content": text}, "finish_reason": None}]})


def _finish(reason: str) -> bytes:
    return _event({"choices": [{"index": 0, "delta": {}, "finish_reason": reason}]})


@app.post("/api/embed")
async def embed(request: Request) -> dict[str, Any]:
    body = await request.json()
    inputs = body.get("input") or []
    inputs = [inputs] if isinstance(inputs, str) else inputs
    return {"model": body.get("model"), "embeddings": [fake_vector(str(t)) for t in inputs]}


def _tool_call(name: str, arguments: dict[str, Any]) -> bytes:
    raw = json.dumps(arguments, ensure_ascii=False)
    half = len(raw) // 2
    first = {"index": 0, "id": f"call_{name}", "type": "function",
             "function": {"name": name, "arguments": raw[:half]}}  # fmt: skip
    rest = {"index": 0, "function": {"arguments": raw[half:]}}
    return _event({"choices": [{"index": 0, "delta": {"tool_calls": [first]}}]}) + _event(
        {"choices": [{"index": 0, "delta": {"tool_calls": [rest]}}]}
    )


NOTES = "Resumo do Nexora\n- agentes que agem no computador\n- sandbox isolado\n"
SHELL = (
    "wc -l notas.md; id -u; "
    "(curl -sS -m 3 https://example.com >/dev/null 2>&1 && echo rede: sim || echo rede: nao); "
    "ls /"
)
WORKSPACE_STEPS = [
    ("crie", "fs_write", {"path": "notas.md", "content": NOTES}),
    ("rode", "shell_exec", {"command": SHELL}),
    ("apague", "fs_delete", {"path": "notas.md"}),
]


def _workspace_step(messages: list[dict[str, Any]], offered: set[str]) -> tuple[str, Any] | None:
    """Próxima ferramenta do workspace pedida na última mensagem do usuário."""
    users = [i for i, m in enumerate(messages) if m.get("role") == "user"]
    if not users:
        return None
    text = str(messages[users[-1]].get("content") or "").lower()
    done = {
        c.get("function", {}).get("name")
        for m in messages[users[-1] :]
        for c in m.get("tool_calls") or []
    }
    for word, name, args in WORKSPACE_STEPS:
        if word in text and name in offered and name not in done:
            return "tool", (name, args)
    return None


def _plan_tools(messages: list[dict[str, Any]], offered: set[str]) -> tuple[str, Any]:
    """Próximo passo do fake-tools: ("text", texto) ou ("tool", (nome, argumentos))."""
    step = _workspace_step(messages, offered)
    if step is not None:
        return step
    last = messages[-1] if messages else {}
    if last.get("role") == "tool":
        content = str(last.get("content") or "")
        body = content.split(">", 1)[-1].rsplit("</untrusted", 1)[0].strip()
        return "text", f"Resultado da ferramenta: {body[:300]}"
    text = str(last.get("content") or "")
    lower = text.lower()
    if "lembre" in lower and "memory_save" in offered:
        return "tool", ("memory_save", {"content": text})
    if ("lembra" in lower or "memória" in lower) and "memory_search" in offered:
        return "tool", ("memory_search", {"query": text})
    if "hora" in lower and "current_time" in offered:
        return "tool", ("current_time", {"timezone": "America/Sao_Paulo"})
    return "text", f"Você disse: {text}"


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
    last = (messages[-1].get("content") or "") if messages else ""
    offered = {t["function"]["name"] for t in body.get("tools") or []}
    plan = _plan_tools(messages, offered) if model == "fake-tools" else ("text", "")
    continuing = model == "fake-length" and any(m["role"] == "assistant" for m in messages[-2:])

    async def gen() -> AsyncIterator[bytes]:
        if model == "fake-length":
            parts = ["fim."] if continuing else ["Começo ", "cortado"]
            reason = "stop" if continuing else "length"
        elif model == "fake-very-slow":  # ~15 s: dá tempo de parar ou derrubar o engine
            parts = [f"parte {i}. " for i in range(1, 31)]
            reason = "stop"
        elif plan[0] == "tool":
            yield _delta("Vou consultar uma ferramenta.")
            yield _tool_call(*plan[1])
            yield _finish("tool_calls")
            yield _event({"choices": [], "usage": {"prompt_tokens": 50, "completion_tokens": 10}})
            yield b"data: [DONE]\n\n"
            return
        elif model == "fake-tools":
            parts = [plan[1]]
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
            prompt = sum(len(m.get("content") or "") for m in messages) // 4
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
