"""Ferramentas do workspace do agente: arquivos e comandos (fatia 6).

Tudo passa pelo sandbox-runner: as operações de arquivo usam os.Root (nada
sai da pasta do agente) e os comandos rodam num contêiner descartável sem
rede, sem root e com limites. A pasta é sempre a do agente da versão
publicada, na organização do context token.
"""

from typing import Any

from app.contracts import ToolValidationError
from app.sandbox.client import RunnerClient
from app.tools.base import ToolContext, ToolOutput, summarize

DEFAULT_READ_CHARS = 20_000
MAX_READ_CHARS = 100_000
DEFAULT_EXEC_TIMEOUT = 60
MAX_EXEC_TIMEOUT = 600
# Saída do comando que vai ao modelo (o runner já corta em 64 KB por fluxo).
MAX_STREAM_CHARS = 12_000


def _path(args: dict[str, Any], key: str = "path") -> str:
    value = str(args.get(key) or "").strip()
    if len(value) > 1024:
        raise ToolValidationError("caminho longo demais")
    return value


def _size(n: int) -> str:
    if n < 1024:
        return f"{n} B"
    if n < 1024 * 1024:
        return f"{n / 1024:.1f} KB"
    return f"{n / 1024 / 1024:.1f} MB"


def _cut(text: str, limit: int) -> str:
    if len(text) <= limit:
        return text
    return text[:limit] + f"\n[... {len(text) - limit} caracteres cortados]"


def make_workspace_tools(runner: RunnerClient) -> dict[str, Any]:
    async def fs_list(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
        entries, truncated = await runner.list(
            ctx.sec.organization_id,
            ctx.agent_id,
            _path(args),
            str(args.get("pattern") or ""),
            bool(args.get("recursive")),
        )
        lines = []
        for e in entries:
            if e.get("type") == "dir":
                lines.append(f"{e['path']}/")
            elif e.get("type") == "symlink":
                lines.append(f"{e['path']} (link)")
            else:
                lines.append(f"{e['path']} ({_size(int(e.get('size', 0)))})")
        if not lines:
            text = "Pasta vazia (ou nenhum item com esse filtro)."
        else:
            text = "\n".join(lines)
            if truncated:
                text += "\n[lista cortada no limite de itens]"
        return ToolOutput(content=text, summary=f"{len(entries)} item(ns)")

    async def fs_read(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
        path = _path(args)
        limit = min(int(args.get("max_chars") or DEFAULT_READ_CHARS), MAX_READ_CHARS)
        # UTF-8 tem até 4 bytes por caractere: lê o bastante e corta depois.
        data, truncated = await runner.read(ctx.sec.organization_id, ctx.agent_id, path, limit * 4)
        if b"\x00" in data:
            raise ToolValidationError("o arquivo não é texto")
        text = data.decode("utf-8", errors="replace")
        if len(text) > limit:
            text, truncated = text[:limit], True
        if truncated:
            text += "\n[arquivo cortado no limite de leitura]"
        return ToolOutput(content=text, summary=summarize(f"{path} ({len(text)} caracteres)"))

    async def fs_write(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
        path = _path(args)
        data = str(args.get("content", "")).encode("utf-8")
        existed = await runner.write(ctx.sec.organization_id, ctx.agent_id, path, data)
        verb = "substituído (versão anterior guardada)" if existed else "criado"
        msg = f"Arquivo {verb}: {path} ({_size(len(data))})"
        return ToolOutput(content=msg, summary=summarize(msg))

    async def fs_edit(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
        path = _path(args)
        await runner.edit(
            ctx.sec.organization_id,
            ctx.agent_id,
            path,
            str(args["old_text"]),
            str(args.get("new_text", "")),
        )
        msg = f"Trecho substituído em {path} (versão anterior guardada)"
        return ToolOutput(content=msg, summary=summarize(msg))

    async def fs_delete(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
        path = _path(args)
        await runner.delete(ctx.sec.organization_id, ctx.agent_id, path)
        msg = f"Movido para a lixeira: {path}"
        return ToolOutput(content=msg, summary=summarize(msg))

    async def shell_exec(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
        command = str(args["command"])
        if not command.strip():
            raise ToolValidationError("informe o comando")
        cap = int(ctx.config.get("timeout_seconds") or DEFAULT_EXEC_TIMEOUT)
        timeout = min(int(args.get("timeout_seconds") or cap), cap, MAX_EXEC_TIMEOUT)
        memory = ctx.config.get("memory_mb")
        res = await runner.exec(
            ctx.sec.organization_id,
            ctx.agent_id,
            run_id=ctx.run_id,
            command=command,
            timeout_seconds=timeout,
            network=bool(ctx.config.get("network")),
            memory_mb=int(memory) if memory else None,
        )
        parts = [f"exit_code: {res.exit_code}"]
        if res.timed_out:
            parts.append(f"(o comando passou de {timeout} s e foi interrompido)")
        if res.stdout:
            parts.append("--- stdout ---\n" + _cut(res.stdout, MAX_STREAM_CHARS))
        if res.stderr:
            parts.append("--- stderr ---\n" + _cut(res.stderr, MAX_STREAM_CHARS))
        if res.truncated:
            parts.append("[saída cortada pelo limite do sandbox]")
        status = "tempo esgotado" if res.timed_out else f"exit {res.exit_code}"
        return ToolOutput(
            content="\n".join(parts),
            summary=f"{status} em {res.duration_ms} ms",
        )

    return {
        "fs_list": fs_list,
        "fs_read": fs_read,
        "fs_write": fs_write,
        "fs_edit": fs_edit,
        "fs_delete": fs_delete,
        "shell_exec": shell_exec,
    }
