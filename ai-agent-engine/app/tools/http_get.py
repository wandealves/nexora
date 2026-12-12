"""Ferramenta http_get (spec, 9.3).

Só https, porta 443, domínio na lista `allowed_domains` do agente
(`*.dominio.com` cobre os subdomínios), sem redes internas: o cliente usa a
política de egress sem nenhum host liberado, então o IP é checado na
conexão (DNS que aponta para dentro também é recusado). Redirects são
seguidos à mão, até 3, rechecando o domínio a cada salto. A resposta é
limitada em tamanho e tipo (texto e JSON); HTML vira texto.
"""

import json
from collections.abc import Callable
from html.parser import HTMLParser
from typing import Any
from urllib.parse import urljoin, urlsplit

import httpx

from app.contracts import ToolExecutionError, ToolValidationError
from app.security.egress import BlockedDestination, EgressPolicy
from app.tools.base import ToolContext, ToolOutput, redact_url, summarize

MAX_REDIRECTS = 3
MAX_BYTES = 1024 * 1024
REDIRECT_STATUSES = frozenset({301, 302, 303, 307, 308})
USER_AGENT = "NexoraAgent/1 (+http_get)"

type ClientFactory = Callable[[], httpx.AsyncClient]


def default_client_factory(timeout_seconds: float) -> ClientFactory:
    # Política própria, sem os hosts internos liberados para provedores.
    policy = EgressPolicy([])
    return lambda: policy.client(httpx.Timeout(timeout_seconds, connect=5))


def domain_allowed(host: str, allowed: list[str]) -> bool:
    host = host.rstrip(".").lower()
    for d in allowed:
        d = d.rstrip(".").lower()
        if d.startswith("*."):
            if host.endswith(d[1:]) and host != d[2:]:
                return True
        elif host == d:
            return True
    return False


def check_target(url: str, allowed: list[str]) -> None:
    try:
        parts = urlsplit(url)
        port = parts.port
    except ValueError as exc:
        raise ToolValidationError("URL inválida") from exc
    host = (parts.hostname or "").rstrip(".").lower()
    if parts.scheme != "https":
        raise ToolValidationError("só URLs https são permitidas")
    if not host:
        raise ToolValidationError("URL sem domínio")
    if parts.username or parts.password:
        raise ToolValidationError("URLs com usuário ou senha não são permitidas")
    if port not in (None, 443):
        raise ToolValidationError("só a porta 443 é permitida")
    if not domain_allowed(host, allowed):
        raise ToolValidationError(f"o domínio {host} não está na lista permitida deste agente")
    try:
        EgressPolicy([]).check_url(url)
    except BlockedDestination as exc:
        raise ToolValidationError("destino interno não permitido") from exc


def _allowed_type(content_type: str) -> bool:
    media = content_type.split(";", 1)[0].strip().lower()
    return (
        media.startswith("text/")
        or media == "application/json"
        or (media.startswith("application/") and media.endswith("+json"))
    )


class _TextExtractor(HTMLParser):
    _SKIP = frozenset({"script", "style", "noscript", "template", "svg"})
    _BLOCK = frozenset({"p", "div", "br", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6"})

    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.parts: list[str] = []
        self._skip = 0

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        if tag in self._SKIP:
            self._skip += 1
        elif tag in self._BLOCK:
            self.parts.append("\n")

    def handle_endtag(self, tag: str) -> None:
        if tag in self._SKIP and self._skip:
            self._skip -= 1

    def handle_data(self, data: str) -> None:
        if not self._skip:
            self.parts.append(data)


def html_to_text(html: str) -> str:
    parser = _TextExtractor()
    parser.feed(html)
    parser.close()
    lines = (" ".join(line.split()) for line in "".join(parser.parts).splitlines())
    return "\n".join(line for line in lines if line)


def make_http_get(client_factory: ClientFactory) -> Any:
    async def http_get(args: dict[str, Any], ctx: ToolContext) -> ToolOutput:
        allowed = [d for d in ctx.config.get("allowed_domains") or [] if isinstance(d, str)]
        if not allowed:
            raise ToolValidationError("nenhum domínio foi liberado para este agente")
        url = str(args["url"])
        async with client_factory() as client:
            for _ in range(MAX_REDIRECTS + 1):
                check_target(url, allowed)
                try:
                    async with client.stream(
                        "GET",
                        url,
                        headers={
                            "Accept": "text/*, application/json;q=0.9",
                            "User-Agent": USER_AGENT,
                        },
                    ) as resp:
                        if resp.status_code in REDIRECT_STATUSES:
                            location = resp.headers.get("location")
                            if not location:
                                raise ToolExecutionError("redirect sem destino")
                            url = urljoin(url, location)
                            continue
                        return await _read(resp, url)
                except BlockedDestination as exc:
                    raise ToolValidationError("destino interno não permitido") from exc
                except httpx.TimeoutException as exc:
                    raise ToolExecutionError("o site não respondeu a tempo") from exc
                except httpx.HTTPError as exc:
                    raise ToolExecutionError("falha de rede ao acessar o site") from exc
        raise ToolExecutionError("redirects demais")

    return http_get


async def _read(resp: httpx.Response, url: str) -> ToolOutput:
    content_type = resp.headers.get("content-type", "")
    if not _allowed_type(content_type):
        raise ToolExecutionError(
            f"tipo de conteúdo não suportado ({content_type.split(';', 1)[0] or 'desconhecido'})"
        )
    body = bytearray()
    truncated = False
    async for chunk in resp.aiter_bytes():
        body += chunk
        if len(body) > MAX_BYTES:
            del body[MAX_BYTES:]
            truncated = True
            break
    text = bytes(body).decode(resp.encoding or "utf-8", errors="replace")
    media = content_type.split(";", 1)[0].strip().lower()
    if media in ("text/html", "application/xhtml+xml"):
        text = html_to_text(text)
    elif media == "application/json" and not truncated:
        try:
            text = json.dumps(json.loads(text), ensure_ascii=False, indent=1)
        except json.JSONDecodeError:
            pass
    header = f"HTTP {resp.status_code} {redact_url(url)}"
    if truncated:
        header += " (resposta cortada em 1 MB)"
    return ToolOutput(
        content=f"{header}\n\n{text}",
        summary=summarize(f"HTTP {resp.status_code} {redact_url(url)}"),
    )
