"""Validação do context token assinado pelo Go (spec, seção 4.3).

O token é a única fonte de organização e usuário do Run: nada no corpo do
comando, nas mensagens ou na saída do modelo altera esses valores.
"""

import base64
from dataclasses import dataclass
from uuid import UUID

import jwt
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey
from cryptography.hazmat.primitives.serialization import load_pem_public_key

from app.contracts import ContextError, SecurityContext


class InvalidContextToken(ContextError):
    code = "invalid_context_token"


@dataclass(frozen=True, slots=True)
class VerifiedContext:
    security: SecurityContext
    run_id: UUID
    agent_version_id: UUID


class ContextTokenVerifier:
    def __init__(self, public_key_pem_b64: str, *, audience: str, issuer: str) -> None:
        if not public_key_pem_b64:
            raise ValueError("ENGINE_CONTEXT_PUBLIC_KEY não definido")
        key = load_pem_public_key(base64.b64decode(public_key_pem_b64))
        if not isinstance(key, Ed25519PublicKey):
            raise ValueError("ENGINE_CONTEXT_PUBLIC_KEY precisa ser uma chave Ed25519")
        self._key = key
        self._audience = audience
        self._issuer = issuer

    def verify(self, token: str, *, run_id: UUID, agent_version_id: UUID) -> VerifiedContext:
        try:
            claims = jwt.decode(
                token,
                self._key,
                algorithms=["EdDSA"],
                audience=self._audience,
                issuer=self._issuer,
                leeway=5,
                options={"require": ["exp", "iat", "aud", "iss", "sub", "jti"]},
            )
            org = UUID(str(claims["org"]))
            user = UUID(str(claims["sub"]))
            run = UUID(str(claims["run"]))
            agv = UUID(str(claims["agv"]))
            scopes = claims.get("scopes") or []
            if not isinstance(scopes, list) or not all(isinstance(s, str) for s in scopes):
                raise InvalidContextToken("scopes inválidos")
        except InvalidContextToken:
            raise
        except (jwt.PyJWTError, KeyError, ValueError, TypeError) as exc:
            raise InvalidContextToken("context token inválido") from exc
        if run != run_id or agv != agent_version_id:
            raise InvalidContextToken("context token não corresponde ao comando")
        return VerifiedContext(
            security=SecurityContext(
                organization_id=org,
                owner_user_id=user,
                scopes=frozenset(scopes),
                token_id=str(claims["jti"]),
            ),
            run_id=run,
            agent_version_id=agv,
        )
