"""Decifragem das credenciais gravadas pelo Go (internal/platform/secrets).

AES-256-GCM com nonce de 12 bytes e a tag no fim do texto cifrado. O AAD é
organization_id || credential_id (16 bytes de cada UUID), o que impede usar
o texto cifrado em outra organização ou em outro registro.
"""

import base64
import binascii
from uuid import UUID

from cryptography.exceptions import InvalidTag
from cryptography.hazmat.primitives.ciphers.aead import AESGCM

from app.contracts import EngineError


class CredentialUnavailable(EngineError):
    code = "credential_unavailable"


def aad(organization_id: UUID, credential_id: UUID) -> bytes:
    return organization_id.bytes + credential_id.bytes


class Keyring:
    def __init__(self, keys: dict[str, bytes]) -> None:
        self._aeads: dict[str, AESGCM] = {}
        for key_id, key in keys.items():
            if not key_id or len(key) != 32:
                raise ValueError(f"chave de credenciais {key_id!r} precisa ter 32 bytes")
            self._aeads[key_id] = AESGCM(key)

    @classmethod
    def from_settings(cls, current_id: str, current_b64: str, old: str) -> Keyring:
        keys: dict[str, bytes] = {}
        if current_b64:
            keys[current_id] = _b64(current_b64, "ENGINE_CREDENTIALS_KEY")
        for entry in (e.strip() for e in old.split(",")):
            if not entry:
                continue
            key_id, sep, value = entry.partition(":")
            if not sep or not key_id or key_id in keys:
                raise ValueError("ENGINE_CREDENTIALS_OLD_KEYS: use key_id:base64, sem repetir")
            keys[key_id] = _b64(value, "ENGINE_CREDENTIALS_OLD_KEYS")
        return cls(keys)

    def open(
        self,
        *,
        key_id: str,
        nonce: bytes,
        ciphertext: bytes,
        organization_id: UUID,
        credential_id: UUID,
    ) -> str:
        aead = self._aeads.get(key_id)
        if aead is None or len(nonce) != 12:
            raise CredentialUnavailable("credencial do provedor indisponível")
        try:
            plain = aead.decrypt(nonce, ciphertext, aad(organization_id, credential_id))
        except InvalidTag as exc:
            raise CredentialUnavailable("credencial do provedor indisponível") from exc
        return plain.decode()


def _b64(value: str, name: str) -> bytes:
    try:
        raw = base64.b64decode(value, validate=True)
    except binascii.Error as exc:
        raise ValueError(f"{name} precisa ser base64") from exc
    if len(raw) != 32:
        raise ValueError(f"{name} precisa ter 32 bytes")
    return raw
