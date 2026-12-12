"""Ferramentas internas (spec, 9.3; workspace e sandbox desde a fatia 6).

Nome, versão, risco e schema de entrada são os mesmos do catálogo do Go
(ai-platform-api/internal/modules/agents/catalog.go); tests/test_tools.py
compara os dois.
"""

import json
from datetime import datetime
from typing import Any
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from app.contracts import RiskLevel, ToolDefinition, ToolValidationError
from app.memory.embeddings import Embeddings, content_hash, vector_literal
from app.sandbox.client import RunnerClient
from app.store import Store
from app.tools.base import Tool, ToolContext, ToolOutput, redact_arguments, redact_url
from app.tools.http_get import ClientFactory, make_http_get
from app.tools.workspace import make_workspace_tools

WEEKDAYS = ["segunda-feira", "terça-feira", "quarta-feira", "quinta-feira", "sexta-feira",
            "sábado", "domingo"]  # fmt: skip


def _object(props: dict[str, Any], *required: str) -> dict[str, Any]:
    schema: dict[str, Any] = {
        "type": "object",
        "properties": props,
        "additionalProperties": False,
    }
    if required:
        schema["required"] = list(required)
    return schema


DEFINITIONS: dict[str, ToolDefinition] = {
    d.name: d
    for d in [
        ToolDefinition(
            name="current_time",
            version="1",
            description="Data e hora atuais no fuso horário informado.",
            input_schema=_object(
                {
                    "timezone": {
                        "type": "string",
                        "description": "Fuso IANA, ex.: America/Sao_Paulo",
                    }
                }
            ),
            risk=RiskLevel.READ,
            idempotent=True,
            timeout_seconds=5,
        ),
        ToolDefinition(
            name="http_get",
            version="1",
            description=(
                "GET em URLs dos domínios permitidos neste agente (texto ou JSON, tamanho "
                "limitado, sem redes internas)."
            ),
            input_schema=_object({"url": {"type": "string", "format": "uri"}}, "url"),
            risk=RiskLevel.READ,
            idempotent=True,
            timeout_seconds=20,
        ),
        ToolDefinition(
            name="memory_search",
            version="1",
            description="Busca nas memórias do usuário e do agente.",
            input_schema=_object(
                {
                    "query": {"type": "string", "maxLength": 1000},
                    "limit": {"type": "integer", "minimum": 1, "maximum": 20},
                },
                "query",
            ),
            risk=RiskLevel.READ,
            idempotent=True,
            timeout_seconds=45,
        ),
        ToolDefinition(
            name="memory_save",
            version="1",
            description="Grava um fato na memória do agente, com a conversa de origem.",
            input_schema=_object({"content": {"type": "string", "maxLength": 2000}}, "content"),
            risk=RiskLevel.DRAFT,
            idempotent=False,
            timeout_seconds=45,
        ),
        ToolDefinition(
            name="fs_list",
            version="1",
            description="Lista arquivos e pastas do workspace do agente (/workspace).",
            input_schema=_object(
                {
                    "path": {
                        "type": "string",
                        "maxLength": 1024,
                        "description": "Pasta; vazio = raiz",
                    },
                    "pattern": {
                        "type": "string",
                        "maxLength": 200,
                        "description": "Filtro, ex.: *.md",
                    },
                    "recursive": {"type": "boolean"},
                }
            ),
            risk=RiskLevel.READ,
            idempotent=True,
            timeout_seconds=30,
        ),
        ToolDefinition(
            name="fs_read",
            version="1",
            description="Lê um arquivo de texto do workspace do agente.",
            input_schema=_object(
                {
                    "path": {"type": "string", "minLength": 1, "maxLength": 1024},
                    "max_chars": {"type": "integer", "minimum": 1, "maximum": 100000},
                },
                "path",
            ),
            risk=RiskLevel.READ,
            idempotent=True,
            timeout_seconds=30,
            max_output_chars=110_000,
        ),
        ToolDefinition(
            name="fs_write",
            version="1",
            description=(
                "Cria ou substitui um arquivo de texto no workspace (a versão anterior é guardada)."
            ),
            input_schema=_object(
                {
                    "path": {"type": "string", "minLength": 1, "maxLength": 1024},
                    "content": {"type": "string", "maxLength": 200000},
                },
                "path",
                "content",
            ),
            risk=RiskLevel.WRITE,
            idempotent=True,
            timeout_seconds=30,
        ),
        ToolDefinition(
            name="fs_edit",
            version="1",
            description=(
                "Substitui um trecho exato (que aparece uma única vez) de um arquivo do workspace."
            ),
            input_schema=_object(
                {
                    "path": {"type": "string", "minLength": 1, "maxLength": 1024},
                    "old_text": {"type": "string", "minLength": 1, "maxLength": 50000},
                    "new_text": {"type": "string", "maxLength": 50000},
                },
                "path",
                "old_text",
                "new_text",
            ),
            risk=RiskLevel.WRITE,
            idempotent=False,
            timeout_seconds=30,
        ),
        ToolDefinition(
            name="fs_delete",
            version="1",
            description="Move um arquivo ou pasta do workspace para a lixeira.",
            input_schema=_object(
                {"path": {"type": "string", "minLength": 1, "maxLength": 1024}}, "path"
            ),
            risk=RiskLevel.DESTRUCTIVE,
            idempotent=False,
            timeout_seconds=30,
        ),
        ToolDefinition(
            name="shell_exec",
            version="1",
            description=(
                "Roda um comando bash num sandbox isolado, na pasta do workspace (sem rede, "
                "salvo se configurado)."
            ),
            input_schema=_object(
                {
                    "command": {"type": "string", "minLength": 1, "maxLength": 4000},
                    "timeout_seconds": {"type": "integer", "minimum": 1, "maximum": 600},
                },
                "command",
            ),
            risk=RiskLevel.WRITE,
            idempotent=False,
            # O runner limita o comando a 600 s; margem para criar e remover o contêiner.
            timeout_seconds=660,
            max_output_chars=30_000,
        ),
        ToolDefinition(
            name="kb_search",
            version="1",
            description=("Busca na base de conhecimento (prévia: ainda sem documentos indexados)."),
            input_schema=_object({"query": {"type": "string", "maxLength": 1000}}, "query"),
            risk=RiskLevel.READ,
            idempotent=True,
            timeout_seconds=5,
        ),
    ]
}


async def current_time(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
    name = str(args.get("timezone") or "UTC")
    try:
        tz = ZoneInfo(name)
    except (ZoneInfoNotFoundError, ValueError) as exc:
        raise ToolValidationError(f"fuso horário desconhecido: {name[:60]}") from exc
    now = datetime.now(tz)
    payload = {
        "timezone": name,
        "datetime": now.isoformat(timespec="seconds"),
        "weekday": WEEKDAYS[now.weekday()],
    }
    return ToolOutput(content=json.dumps(payload, ensure_ascii=False), summary=payload["datetime"])


async def kb_search(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
    return ToolOutput(
        content="A base de conhecimento ainda não tem documentos indexados. Nenhum resultado.",
        summary="0 resultados (base ainda sem documentos)",
    )


def _memory_tools(store: Store, embeddings: Embeddings, min_score: float) -> tuple[Any, Any]:
    async def memory_search(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
        query = str(args["query"]).strip()
        if not query:
            raise ToolValidationError("informe o que buscar")
        vector = await embeddings.embed(query)
        hits = await store.search_memories(
            ctx.sec,
            agent_id=ctx.agent_id,
            vector=vector_literal(vector),
            limit=int(args.get("limit") or 5),
            min_score=min_score,
        )
        items = [
            {
                "content": h.content,
                "source": h.source,
                "created_at": h.created_at.date().isoformat(),
                "score": round(h.score, 3),
            }
            for h in hits
        ]
        # O resumo não leva o conteúdo: memórias podem ser confidenciais (11.2).
        return ToolOutput(
            content=json.dumps({"results": items}, ensure_ascii=False),
            summary=f"{len(items)} memória(s) encontrada(s)",
        )

    async def memory_save(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
        content = " ".join(str(args["content"]).split())
        if not content:
            raise ToolValidationError("o conteúdo da memória está vazio")
        vector = await embeddings.embed(content)
        created = await store.save_memory(
            ctx.sec,
            agent_id=ctx.agent_id,
            content=content,
            content_hash=content_hash(content),
            vector=vector_literal(vector),
            embedding_model=embeddings.model,
            source="tool:memory_save",
        )
        message = "Memória salva." if created else "Essa memória já estava salva."
        return ToolOutput(content=message, summary=message)

    return memory_search, memory_save


def _redact_http_get(args: dict[str, Any]) -> dict[str, Any]:
    out = redact_arguments(args)
    if isinstance(args.get("url"), str):
        out["url"] = redact_url(args["url"])
    return out


def _redact_content(args: dict[str, Any]) -> dict[str, Any]:
    """fs_write/fs_edit: o conteúdo não vai para auditoria nem eventos, só o tamanho."""
    out = redact_arguments(args)
    for key in ("content", "old_text", "new_text"):
        if isinstance(args.get(key), str):
            out[key] = f"[{len(args[key])} caracteres]"
    return out


_REDACTORS = {
    "http_get": _redact_http_get,
    "fs_write": _redact_content,
    "fs_edit": _redact_content,
}


def build_tools(
    *,
    store: Store,
    embeddings: Embeddings,
    http_client: ClientFactory,
    memory_min_score: float,
    runner: RunnerClient,
) -> dict[str, Tool]:
    memory_search, memory_save = _memory_tools(store, embeddings, memory_min_score)
    executors = {
        "current_time": current_time,
        "http_get": make_http_get(http_client),
        "memory_search": memory_search,
        "memory_save": memory_save,
        "kb_search": kb_search,
        **make_workspace_tools(runner),
    }
    tools: dict[str, Tool] = {}
    for name, definition in DEFINITIONS.items():
        tools[name] = Tool(
            definition=definition,
            run=executors[name],
            # memory_save deduplica por conteúdo no escopo: repetir não duplica.
            resume_safe=definition.idempotent or name == "memory_save",
            redact=_REDACTORS.get(name),
        )
    return tools
