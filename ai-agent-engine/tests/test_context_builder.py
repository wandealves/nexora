import uuid

import pytest

from app.contracts import ChatMessage, ContextWindowExceeded, Role
from app.runtime import context_builder
from app.snapshot import AgentSnapshot, UnsupportedSnapshot
from tests.integration import snapshot


def agent(**changes: object) -> AgentSnapshot:
    raw = snapshot(uuid.uuid4(), uuid.uuid4(), uuid.uuid4(), "m")
    raw.update(changes)
    return AgentSnapshot.parse(raw)


def msg(role: Role, text: str) -> ChatMessage:
    return ChatMessage(role=role, content=text)


def test_system_prompt_has_platform_rules_then_agent() -> None:
    a = agent(role="Suporte", objectives=["Resolver dúvidas"], instructions="Seja breve.")
    prompt = context_builder.system_prompt(a)
    assert prompt.startswith(context_builder.PLATFORM_INSTRUCTIONS)
    assert prompt.index("Papel: Suporte") < prompt.index("## Instruções do agente")
    assert "- Resolver dúvidas" in prompt and prompt.endswith("Seja breve.")


def test_keeps_full_history_when_it_fits() -> None:
    history = [msg(Role.USER, "a"), msg(Role.ASSISTANT, "b"), msg(Role.USER, "c")]
    out = context_builder.build(agent(), history, context_window=8000, max_output_tokens=500)
    assert [m.content for m in out[1:]] == ["a", "b", "c"]
    assert out[0].role == Role.SYSTEM


def test_cuts_oldest_and_never_starts_with_assistant() -> None:
    long = "x" * 4000  # ~1000 tokens
    history = [
        msg(Role.USER, long),
        msg(Role.ASSISTANT, long),
        msg(Role.USER, "pergunta antiga"),
        msg(Role.ASSISTANT, "resposta antiga"),
        msg(Role.USER, "atual"),
    ]
    # Cabe o sistema, a mensagem atual e pouco mais.
    out = context_builder.build(agent(), history, context_window=1600, max_output_tokens=200)
    contents = [m.content for m in out[1:]]
    assert contents[-1] == "atual"
    assert long not in contents
    assert out[1].role == Role.USER


def test_drops_orphan_assistant_reply_at_the_cut() -> None:
    history = [
        msg(Role.USER, "y" * 3000),  # ~750 tokens: não cabe com o resto
        msg(Role.ASSISTANT, "curta"),
        msg(Role.USER, "atual"),
    ]
    out = context_builder.build(agent(), history, context_window=1000, max_output_tokens=200)
    assert [m.content for m in out[1:]] == ["atual"]


def test_current_message_that_does_not_fit_fails() -> None:
    history = [msg(Role.USER, "z" * 40000)]
    with pytest.raises(ContextWindowExceeded):
        context_builder.build(agent(), history, context_window=4000, max_output_tokens=500)


def test_unknown_snapshot_version_is_refused() -> None:
    raw = snapshot(uuid.uuid4(), uuid.uuid4(), uuid.uuid4(), "m")
    raw["schema_version"] = 2
    with pytest.raises(UnsupportedSnapshot):
        AgentSnapshot.parse(raw)
