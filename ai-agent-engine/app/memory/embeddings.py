"""Embeddings da plataforma (spec, 11.1, com o ajuste da fatia 5).

O serviço é configurado pelo operador (EMBEDDINGS_URL, padrão o Ollama do
compose, e EMBEDDINGS_MODEL, padrão bge-m3), não pelo usuário: é um destino
confiável por configuração e fica fora da regra de egress dos provedores.
A dimensão precisa bater com a coluna `memories.embedding` (1024).
"""

import hashlib
import math

import httpx

from app.contracts import EmbeddingsUnavailable

DIMENSIONS = 1024
MAX_INPUT_CHARS = 8000


class Embeddings:
    def __init__(
        self,
        base_url: str,
        model: str,
        *,
        timeout_seconds: float = 60,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self._url = base_url.rstrip("/") + "/api/embed"
        self.model = model
        self._timeout = httpx.Timeout(timeout_seconds, connect=5)
        self._transport = transport

    async def embed(self, text: str) -> list[float]:
        async with httpx.AsyncClient(
            transport=self._transport,
            timeout=self._timeout,
            follow_redirects=False,
            trust_env=False,
        ) as client:
            try:
                resp = await client.post(
                    self._url, json={"model": self.model, "input": [text[:MAX_INPUT_CHARS]]}
                )
            except httpx.HTTPError as exc:
                raise EmbeddingsUnavailable("o serviço de embeddings não respondeu") from exc
        if resp.status_code != 200:
            raise EmbeddingsUnavailable(f"o serviço de embeddings respondeu {resp.status_code}")
        try:
            vectors = resp.json()["embeddings"]
            vector = [float(x) for x in vectors[0]]
        except (ValueError, KeyError, IndexError, TypeError) as exc:
            raise EmbeddingsUnavailable("resposta inválida do serviço de embeddings") from exc
        if len(vector) != DIMENSIONS or not all(math.isfinite(x) for x in vector):
            raise EmbeddingsUnavailable(
                f"o modelo de embeddings precisa gerar {DIMENSIONS} dimensões"
            )
        return vector


def vector_literal(vector: list[float]) -> str:
    """Formato de texto do pgvector, usado com `%s::vector`."""
    return "[" + ",".join(repr(x) for x in vector) + "]"


def content_hash(content: str) -> bytes:
    """Hash para deduplicação por escopo; o Go usa a mesma normalização."""
    normalized = " ".join(content.split()).lower()
    return hashlib.sha256(normalized.encode()).digest()
