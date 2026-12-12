"""Cliente do sandbox-runner (fatia 6).

O runner guarda a pasta de cada agente e roda os comandos em contêineres
descartáveis. O engine só fala com ele por HTTP numa rede interna, com um
token; nunca acessa o Docker diretamente. Organização e agente vêm do
context token e do snapshot, nunca dos argumentos do modelo.
"""

from dataclasses import dataclass
from typing import Any
from uuid import UUID

import httpx

from app.contracts import ToolError, ToolExecutionError, ToolValidationError


class SandboxUnavailable(ToolError):
    code = "sandbox_unavailable"


# Erros do runner que o modelo pode corrigir (mensagem segura, em português).
_RUNNER_MESSAGES = {
    "not_found": "arquivo ou pasta não encontrado",
    "invalid_path": "caminho inválido ou fora do workspace",
    "is_dir": "o caminho é uma pasta",
    "not_dir": "o caminho não é uma pasta",
    "too_large": "arquivo maior que o limite (10 MB)",
    "internal_reserved": "a pasta .nexora é reservada",
    "no_match": "o trecho a substituir não foi encontrado no arquivo",
    "many_matches": "o trecho a substituir aparece mais de uma vez; inclua mais contexto",
    "binary": "o arquivo não é texto",
    "bad_command": "comando vazio, longo demais ou inválido",
}


@dataclass(frozen=True, slots=True)
class ExecResult:
    exit_code: int
    stdout: str
    stderr: str
    truncated: bool
    timed_out: bool
    duration_ms: int
    runtime: str


class RunnerClient:
    def __init__(self, base_url: str, token: str, client: httpx.AsyncClient | None = None) -> None:
        self._base = base_url.rstrip("/")
        self._client = client or httpx.AsyncClient(timeout=httpx.Timeout(30, connect=5))
        self._headers = {"Authorization": f"Bearer {token}"}

    async def aclose(self) -> None:
        await self._client.aclose()

    def _url(self, org: UUID, agent: UUID, suffix: str) -> str:
        return f"{self._base}/v1/workspaces/{org}/{agent}{suffix}"

    async def _request(
        self, method: str, url: str, *, wait_seconds: float | None = None, **kwargs: Any
    ) -> httpx.Response:
        try:
            resp = await self._client.request(
                method,
                url,
                headers=self._headers,
                timeout=wait_seconds if wait_seconds is not None else httpx.USE_CLIENT_DEFAULT,
                **kwargs,
            )
        except httpx.HTTPError as exc:
            raise SandboxUnavailable("o sandbox está indisponível no momento") from exc
        if resp.status_code < 300:
            return resp
        try:
            code = str(resp.json().get("code", ""))
        except ValueError:
            code = ""
        if code in _RUNNER_MESSAGES:
            raise ToolValidationError(_RUNNER_MESSAGES[code])
        if code == "sandbox_image_missing" or resp.status_code >= 500:
            raise SandboxUnavailable("o sandbox está indisponível no momento")
        raise ToolExecutionError("o sandbox recusou o pedido")

    async def list(
        self, org: UUID, agent: UUID, path: str, pattern: str, recursive: bool
    ) -> tuple[list[dict[str, Any]], bool]:
        params = {"path": path, "glob": pattern, "recursive": "1" if recursive else "0"}
        resp = await self._request("GET", self._url(org, agent, "/files"), params=params)
        body = resp.json()
        return list(body.get("entries") or []), bool(body.get("truncated"))

    async def read(self, org: UUID, agent: UUID, path: str, max_bytes: int) -> tuple[bytes, bool]:
        params = {"path": path, "max": str(max_bytes)}
        resp = await self._request("GET", self._url(org, agent, "/files/content"), params=params)
        return resp.content, resp.headers.get("X-Truncated") == "true"

    async def write(self, org: UUID, agent: UUID, path: str, data: bytes) -> bool:
        params = {"path": path, "history": "1"}
        resp = await self._request(
            "PUT", self._url(org, agent, "/files/content"), params=params, content=data
        )
        return bool(resp.json().get("existed"))

    async def edit(self, org: UUID, agent: UUID, path: str, old: str, new: str) -> None:
        await self._request(
            "POST",
            self._url(org, agent, "/files/edit"),
            json={"path": path, "old": old, "new": new},
        )

    async def delete(self, org: UUID, agent: UUID, path: str) -> str:
        resp = await self._request("DELETE", self._url(org, agent, "/files"), params={"path": path})
        return str(resp.json().get("trash_path", ""))

    async def exec(
        self,
        org: UUID,
        agent: UUID,
        *,
        run_id: UUID,
        command: str,
        timeout_seconds: int,
        network: bool,
        memory_mb: int | None,
    ) -> ExecResult:
        body: dict[str, Any] = {
            "command": command,
            "run_id": str(run_id),
            "timeout_seconds": timeout_seconds,
            "network": network,
        }
        if memory_mb:
            body["memory_mb"] = memory_mb
        # O runner espera o comando terminar: margem sobre o tempo limite.
        resp = await self._request(
            "POST", self._url(org, agent, "/exec"), json=body, wait_seconds=timeout_seconds + 30
        )
        data = resp.json()
        return ExecResult(
            exit_code=int(data.get("exit_code", -1)),
            stdout=str(data.get("stdout", "")),
            stderr=str(data.get("stderr", "")),
            truncated=bool(data.get("truncated")),
            timed_out=bool(data.get("timed_out")),
            duration_ms=int(data.get("duration_ms", 0)),
            runtime=str(data.get("runtime", "")),
        )
