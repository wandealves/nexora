"""Saída de rede do engine com proteção contra SSRF (spec, seção 14).

A mesma regra do Go (internal/platform/egress): o IP é checado na hora da
conexão, depois da resolução de DNS, o que cobre nomes que resolvem para
endereços internos e DNS rebinding. A conexão é aberta no IP já checado; o
TLS continua validando o nome original (SNI). A exceção são os host:porta
liberados pelo administrador (PROVIDER_ALLOWED_HOSTS). Fora dessa lista, só
https. Redirects não são seguidos e proxies do ambiente são ignorados.
"""

import ipaddress
import socket
from collections.abc import Iterable
from urllib.parse import urlsplit

import anyio
import httpcore
import httpx
from httpcore._backends.base import SOCKET_OPTION

from app.contracts import EngineError

type IP = ipaddress.IPv4Address | ipaddress.IPv6Address


class BlockedDestination(EngineError):
    code = "blocked_destination"


_PRIVATE_AND_RESERVED = [
    ipaddress.ip_network(n)
    for n in (
        # IsPrivate do Go
        "10.0.0.0/8",
        "172.16.0.0/12",
        "192.168.0.0/16",
        "fc00::/7",
        # loopback, link-local e "não global unicast" do Go
        "127.0.0.0/8",
        "::1/128",
        "169.254.0.0/16",
        "fe80::/10",
        "255.255.255.255/32",
        # mesma lista de blockedPrefixes do Go
        "0.0.0.0/8",
        "100.64.0.0/10",
        "192.0.0.0/24",
        "192.0.2.0/24",
        "198.18.0.0/15",
        "198.51.100.0/24",
        "203.0.113.0/24",
        "240.0.0.0/4",
        "64:ff9b::/96",
        "64:ff9b:1::/48",
        "2001::/32",
        "2001:db8::/32",
        "2002::/16",
        "100::/64",
    )
]


def is_blocked(ip: IP) -> bool:
    if isinstance(ip, ipaddress.IPv6Address) and ip.ipv4_mapped is not None:
        ip = ip.ipv4_mapped
    if ip.is_multicast or ip.is_unspecified:
        return True
    return any(ip.version == net.version and ip in net for net in _PRIVATE_AND_RESERVED)


class EgressPolicy:
    def __init__(self, allowed_hosts: Iterable[str]) -> None:
        self._allowed: set[str] = set()
        for entry in allowed_hosts:
            host, sep, port = entry.strip().rpartition(":")
            if not sep or not host or not port.isdigit():
                raise ValueError(f"PROVIDER_ALLOWED_HOSTS: {entry!r} precisa ser host:porta")
            self._allowed.add(f"{host.strip('[]').lower()}:{int(port)}")

    def allowed(self, host: str, port: int) -> bool:
        return f"{host.strip('[]').lower()}:{port}" in self._allowed

    def check_url(self, url: str) -> None:
        """Recusa antes de conectar o que já se sabe proibido (esquema e IP literal)."""
        parts = urlsplit(url)
        host = (parts.hostname or "").rstrip(".").lower()
        if parts.scheme not in ("http", "https") or not host:
            raise BlockedDestination("URL de provedor inválida")
        port = parts.port or (443 if parts.scheme == "https" else 80)
        if self.allowed(host, port):
            return
        if parts.scheme != "https":
            raise BlockedDestination("o provedor precisa usar https")
        if host == "localhost" or host.endswith(".localhost"):
            raise BlockedDestination("destino interno não permitido")
        try:
            literal = ipaddress.ip_address(host)
        except ValueError:
            return
        if is_blocked(literal):
            raise BlockedDestination("destino interno não permitido")

    def client(self, timeout: httpx.Timeout) -> httpx.AsyncClient:
        transport = httpx.AsyncHTTPTransport(trust_env=False, retries=0)
        # O httpx não expõe o backend de rede; troca-se o pool por um igual
        # com o backend que checa o IP. tests/test_egress.py garante que a
        # checagem continua valendo após atualizações do httpx.
        transport._pool = httpcore.AsyncConnectionPool(
            ssl_context=httpx.create_ssl_context(trust_env=False),
            max_connections=50,
            max_keepalive_connections=10,
            keepalive_expiry=30.0,
            network_backend=_GuardedBackend(self),
        )
        return httpx.AsyncClient(
            transport=transport, timeout=timeout, follow_redirects=False, trust_env=False
        )


class _GuardedBackend(httpcore.AnyIOBackend):
    def __init__(self, policy: EgressPolicy) -> None:
        self._policy = policy

    async def connect_tcp(
        self,
        host: str,
        port: int,
        timeout: float | None = None,  # noqa: ASYNC109 (assinatura do httpcore)
        local_address: str | None = None,
        socket_options: Iterable[SOCKET_OPTION] | None = None,
    ) -> httpcore.AsyncNetworkStream:
        if self._policy.allowed(host, port):
            return await super().connect_tcp(host, port, timeout, local_address, socket_options)
        infos = await anyio.getaddrinfo(host, port, type=socket.SOCK_STREAM)
        last_error: Exception | None = None
        for _family, _type, _proto, _canon, sockaddr in infos:
            ip = ipaddress.ip_address(str(sockaddr[0]).split("%", 1)[0])
            if is_blocked(ip):
                continue
            try:
                return await super().connect_tcp(
                    str(ip), port, timeout, local_address, socket_options
                )
            except httpcore.ConnectError as exc:
                last_error = exc
        if last_error is not None:
            raise last_error
        raise BlockedDestination("destino interno não permitido")
