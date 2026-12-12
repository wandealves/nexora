"""Quando uma ferramenta exige aprovação (Approval Center, fatia 6).

Depende do risco da ferramenta e da autonomia do agente:

    risco \\ autonomia     assistant  assisted  controlled_autonomous  proactive
    read, draft           auto       auto      auto                   auto
    write                 aprovação  aprovação auto                   auto
    destructive           aprovação  aprovação aprovação              auto
    external_irreversible aprovação  aprovação aprovação              aprovação

Autonomia desconhecida conta como a mais restrita.
"""

import hashlib
import json
from typing import Any
from uuid import UUID

from app.contracts import RiskLevel
from app.tools.base import redact_url

_AUTO: dict[str, frozenset[RiskLevel]] = {
    "assistant": frozenset({RiskLevel.READ, RiskLevel.DRAFT}),
    "assisted": frozenset({RiskLevel.READ, RiskLevel.DRAFT}),
    "controlled_autonomous": frozenset({RiskLevel.READ, RiskLevel.DRAFT, RiskLevel.WRITE}),
    "proactive": frozenset(
        {RiskLevel.READ, RiskLevel.DRAFT, RiskLevel.WRITE, RiskLevel.DESTRUCTIVE}
    ),
}


def requires_approval(risk: RiskLevel, autonomy: str) -> bool:
    return risk not in _AUTO.get(autonomy, _AUTO["assistant"])


def payload_hash(
    *, tool: str, version: str, arguments: dict[str, Any], run_id: UUID, tool_call_id: str
) -> str:
    """Hash do que foi aprovado: mudou qualquer coisa, a aprovação não vale."""
    canonical = json.dumps(
        {
            "tool": tool,
            "version": version,
            "arguments": arguments,
            "run_id": str(run_id),
            "tool_call_id": tool_call_id,
        },
        sort_keys=True,
        separators=(",", ":"),
        ensure_ascii=False,
    )
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


PREVIEW_STRING_CHARS = 4000


def preview_arguments(args: dict[str, Any]) -> dict[str, Any]:
    """Argumentos para quem decide: precisa ver o que vai ser escrito ou
    executado, então os textos vão quase inteiros (até 4000 caracteres).
    URLs perdem usuário, senha e query string, que podem levar tokens."""
    out: dict[str, Any] = {}
    for key, value in list(args.items())[:20]:
        if key == "url" and isinstance(value, str):
            out[key] = redact_url(value)
        elif isinstance(value, str):
            out[key] = (
                value
                if len(value) <= PREVIEW_STRING_CHARS
                else value[:PREVIEW_STRING_CHARS] + f"… [+{len(value) - PREVIEW_STRING_CHARS}]"
            )
        elif isinstance(value, bool | int | float) or value is None:
            out[key] = value
        else:
            text = json.dumps(value, ensure_ascii=False)
            out[key] = text[:PREVIEW_STRING_CHARS]
    return out
