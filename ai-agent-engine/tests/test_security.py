import asyncio
import base64
import ipaddress
import time
import uuid
from collections.abc import AsyncIterator

import httpx
import jwt
import pytest
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.serialization import (
    Encoding,
    NoEncryption,
    PrivateFormat,
    PublicFormat,
)

from app.security.contexttoken import ContextTokenVerifier, InvalidContextToken
from app.security.credentials import CredentialUnavailable, Keyring
from app.security.egress import BlockedDestination, EgressPolicy, is_blocked

# ------------------------------------------------------------ context token

RUN = uuid.uuid4()
AGV = uuid.uuid4()
ORG = uuid.uuid4()
USER = uuid.uuid4()


def _keypair() -> tuple[str, str]:
    key = Ed25519PrivateKey.generate()
    priv = key.private_bytes(Encoding.PEM, PrivateFormat.PKCS8, NoEncryption()).decode()
    pub = key.public_key().public_bytes(Encoding.PEM, PublicFormat.SubjectPublicKeyInfo)
    return priv, base64.b64encode(pub).decode()


PRIV, PUB = _keypair()


def _token(priv: str = PRIV, **overrides: object) -> str:
    now = int(time.time())
    claims: dict[str, object] = {
        "iss": "nexora-api",
        "aud": "nexora-engine",
        "sub": str(USER),
        "org": str(ORG),
        "run": str(RUN),
        "agv": str(AGV),
        "scopes": [],
        "iat": now,
        "exp": now + 60,
        "jti": "j1",
    }
    claims.update(overrides)
    return jwt.encode({k: v for k, v in claims.items() if v is not None}, priv, algorithm="EdDSA")


def _verifier() -> ContextTokenVerifier:
    return ContextTokenVerifier(PUB, audience="nexora-engine", issuer="nexora-api")


def test_context_token_gives_tenant_from_claims() -> None:
    ctx = _verifier().verify(_token(), run_id=RUN, agent_version_id=AGV)
    assert ctx.security.organization_id == ORG
    assert ctx.security.owner_user_id == USER
    assert ctx.security.scopes == frozenset()


@pytest.mark.parametrize(
    "token",
    [
        _token(aud="outra"),
        _token(iss="outro"),
        _token(exp=int(time.time()) - 60),
        _token(org="nao-e-uuid"),
        _token(org=None),
        _token(jti=None),
        _token(scopes="tudo"),
        _token(priv=_keypair()[0]),
        "nao.e.jwt",
    ],
)
def test_context_token_rejects_invalid(token: str) -> None:
    with pytest.raises(InvalidContextToken):
        _verifier().verify(token, run_id=RUN, agent_version_id=AGV)


def test_context_token_must_match_command() -> None:
    with pytest.raises(InvalidContextToken):
        _verifier().verify(_token(), run_id=uuid.uuid4(), agent_version_id=AGV)
    with pytest.raises(InvalidContextToken):
        _verifier().verify(_token(), run_id=RUN, agent_version_id=uuid.uuid4())


def test_context_token_rejects_hs256_with_public_key_as_secret() -> None:
    forged = jwt.encode({"sub": str(USER)}, "segredo-com-32-bytes-ou-mais-....", algorithm="HS256")
    with pytest.raises(InvalidContextToken):
        _verifier().verify(forged, run_id=RUN, agent_version_id=AGV)


# ------------------------------------------------------------- credenciais

# Mesmo vetor de internal/platform/secrets/keyring_test.go (TestOpenEngineVector).
VECTOR_KEY = bytes(range(32))
VECTOR_NONCE = bytes(range(12))
VECTOR_ORG = uuid.UUID("01000000-0000-7000-8000-000000000001")
VECTOR_CRED = uuid.UUID("01000000-0000-7000-8000-000000000002")
VECTOR_CT = bytes.fromhex("3469fb6da091ad69a025f2a6c58c0b19e662af782a7140e8ba14f78591bbf33abc")


def test_keyring_opens_go_format() -> None:
    ring = Keyring.from_settings("c1", base64.b64encode(VECTOR_KEY).decode(), "")
    plain = ring.open(
        key_id="c1",
        nonce=VECTOR_NONCE,
        ciphertext=VECTOR_CT,
        organization_id=VECTOR_ORG,
        credential_id=VECTOR_CRED,
    )
    assert plain == "sk-vetor-de-teste"


def test_keyring_supports_old_keys() -> None:
    ring = Keyring.from_settings(
        "c2", base64.b64encode(b"x" * 32).decode(), "c1:" + base64.b64encode(VECTOR_KEY).decode()
    )
    plain = ring.open(
        key_id="c1",
        nonce=VECTOR_NONCE,
        ciphertext=VECTOR_CT,
        organization_id=VECTOR_ORG,
        credential_id=VECTOR_CRED,
    )
    assert plain == "sk-vetor-de-teste"


@pytest.mark.parametrize(
    ("key_id", "org", "cred", "ct"),
    [
        ("c9", VECTOR_ORG, VECTOR_CRED, VECTOR_CT),  # key_id desconhecido
        ("c1", uuid.uuid4(), VECTOR_CRED, VECTOR_CT),  # outra organização
        ("c1", VECTOR_ORG, uuid.uuid4(), VECTOR_CT),  # outro registro
        ("c1", VECTOR_ORG, VECTOR_CRED, VECTOR_CT[:-1] + b"\x00"),  # adulterado
    ],
)
def test_keyring_refuses_wrong_context(
    key_id: str, org: uuid.UUID, cred: uuid.UUID, ct: bytes
) -> None:
    ring = Keyring({"c1": VECTOR_KEY})
    with pytest.raises(CredentialUnavailable):
        ring.open(
            key_id=key_id,
            nonce=VECTOR_NONCE,
            ciphertext=ct,
            organization_id=org,
            credential_id=cred,
        )


def test_keyring_rejects_bad_config() -> None:
    with pytest.raises(ValueError):
        Keyring.from_settings("c1", base64.b64encode(b"curta").decode(), "")
    with pytest.raises(ValueError):
        Keyring.from_settings("c1", "", "sem-separador")


# ------------------------------------------------------------------ egress


@pytest.mark.parametrize(
    ("ip", "blocked"),
    [
        ("8.8.8.8", False),
        ("2606:4700:4700::1111", False),
        ("10.1.2.3", True),
        ("172.16.0.1", True),
        ("192.168.1.1", True),
        ("127.0.0.1", True),
        ("169.254.169.254", True),
        ("100.64.0.1", True),
        ("0.0.0.0", True),  # noqa: S104 (é o caso testado)
        ("255.255.255.255", True),
        ("224.0.0.1", True),
        ("::1", True),
        ("::", True),
        ("fe80::1", True),
        ("fd00::1", True),
        ("::ffff:10.0.0.1", True),
        ("::ffff:8.8.8.8", False),
        ("64:ff9b::a00:1", True),
        ("2002:a00:1::", True),
        ("2001:db8::1", True),
        ("ff02::1", True),
    ],
)
def test_is_blocked_matches_go(ip: str, blocked: bool) -> None:
    assert is_blocked(ipaddress.ip_address(ip)) is blocked


@pytest.mark.parametrize(
    "url",
    [
        "http://api.exemplo.com/v1",
        "https://localhost/v1",
        "https://api.localhost/v1",
        "https://169.254.169.254/v1",
        "https://[::1]/v1",
        "ftp://api.exemplo.com",
    ],
)
def test_check_url_refuses(url: str) -> None:
    with pytest.raises(BlockedDestination):
        EgressPolicy([]).check_url(url)


def test_check_url_allows_listed_internal_host() -> None:
    EgressPolicy(["ollama:11434"]).check_url("http://ollama:11434")
    EgressPolicy([]).check_url("https://api.exemplo.com/v1")


@pytest.fixture
async def local_port() -> AsyncIterator[int]:
    async def handle(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        await reader.readuntil(b"\r\n\r\n")
        writer.write(b"HTTP/1.1 200 OK\r\ncontent-length: 2\r\nconnection: close\r\n\r\nok")
        await writer.drain()
        writer.close()

    server = await asyncio.start_server(handle, "127.0.0.1", 0)
    async with server:
        yield server.sockets[0].getsockname()[1]


async def test_client_blocks_name_that_resolves_to_internal_ip(local_port: int) -> None:
    # "localhost" resolve para 127.0.0.1: a checagem acontece na conexão.
    async with EgressPolicy([]).client(httpx.Timeout(2)) as client:
        with pytest.raises(BlockedDestination):
            await client.get(f"http://localhost:{local_port}/")


async def test_client_connects_to_allowed_internal_host(local_port: int) -> None:
    async with EgressPolicy([f"127.0.0.1:{local_port}"]).client(httpx.Timeout(2)) as client:
        resp = await client.get(f"http://127.0.0.1:{local_port}/")
    assert resp.text == "ok"


async def test_client_ignores_proxy_env(monkeypatch: pytest.MonkeyPatch, local_port: int) -> None:
    monkeypatch.setenv("HTTP_PROXY", "http://proxy-que-nao-existe:1")
    async with EgressPolicy([f"127.0.0.1:{local_port}"]).client(httpx.Timeout(2)) as client:
        resp = await client.get(f"http://127.0.0.1:{local_port}/")
    assert resp.status_code == 200
