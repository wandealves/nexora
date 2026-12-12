"""sandbox-runner falso em memória, com a mesma API HTTP do real."""

import json
from dataclasses import dataclass, field
from typing import Any

import httpx

from app.sandbox.client import RunnerClient

TOKEN = "t" * 40


@dataclass
class FakeRunner:
    files: dict[tuple[str, str], dict[str, bytes]] = field(default_factory=dict)
    calls: list[tuple[str, str, dict[str, Any]]] = field(default_factory=list)
    exec_result: dict[str, Any] = field(
        default_factory=lambda: {
            "exit_code": 0,
            "stdout": "ok\n",
            "stderr": "",
            "truncated": False,
            "timed_out": False,
            "duration_ms": 12,
            "runtime": "runc",
        }
    )
    down: bool = False

    def client(self) -> RunnerClient:
        return RunnerClient(
            "http://runner",
            TOKEN,
            client=httpx.AsyncClient(transport=httpx.MockTransport(self.handle)),
        )

    def ws(self, org: Any, agent: Any) -> dict[str, bytes]:
        return self.files.setdefault((str(org), str(agent)), {})

    def handle(self, req: httpx.Request) -> httpx.Response:
        if self.down:
            raise httpx.ConnectError("sem runner")
        if req.headers.get("Authorization") != f"Bearer {TOKEN}":
            return httpx.Response(401, json={"code": "unauthorized"})
        parts = req.url.path.strip("/").split("/")
        # v1/workspaces/{org}/{agent}/<rest>
        org, agent, rest = parts[2], parts[3], "/".join(parts[4:])
        ws = self.ws(org, agent)
        q = dict(req.url.params)
        body: dict[str, Any] = {}
        if req.content and req.headers.get("content-type", "").startswith("application/json"):
            body = json.loads(req.content)
        self.calls.append((req.method, rest, {**q, **body}))
        path = q.get("path", body.get("path", ""))
        if path.startswith("..") or path.startswith("/"):
            return httpx.Response(400, json={"code": "invalid_path"})
        if rest == "files" and req.method == "GET":
            entries = [
                {"path": p, "type": "file", "size": len(d)}
                for p, d in sorted(ws.items())
                if p.startswith(path)
            ]
            return httpx.Response(200, json={"entries": entries, "truncated": False})
        if rest == "files/content" and req.method == "GET":
            if path not in ws:
                return httpx.Response(404, json={"code": "not_found"})
            data = ws[path]
            limit = int(q.get("max") or len(data))
            headers = {"X-Truncated": "true"} if len(data) > limit else {}
            return httpx.Response(200, content=data[:limit], headers=headers)
        if rest == "files/content" and req.method == "PUT":
            existed = path in ws
            ws[path] = req.content
            return httpx.Response(
                200, json={"path": path, "size": len(req.content), "existed": existed}
            )
        if rest == "files/edit":
            text = ws.get(path, b"").decode()
            n = text.count(body["old"])
            if path not in ws:
                return httpx.Response(404, json={"code": "not_found"})
            if n == 0:
                return httpx.Response(422, json={"code": "no_match"})
            if n > 1:
                return httpx.Response(422, json={"code": "many_matches"})
            ws[path] = text.replace(body["old"], body["new"]).encode()
            return httpx.Response(200, json={"path": path})
        if rest == "files" and req.method == "DELETE":
            if path not in ws:
                return httpx.Response(404, json={"code": "not_found"})
            del ws[path]
            return httpx.Response(200, json={"trash_path": f".nexora/trash/{path}"})
        if rest == "exec":
            return httpx.Response(200, json=self.exec_result)
        return httpx.Response(404, json={"code": "not_found"})
