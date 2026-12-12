"""Política de aprovação e ferramentas do workspace com o runner falso."""

import uuid
from typing import Any

import pytest

from app.contracts import RiskLevel, SecurityContext, ToolValidationError
from app.sandbox.client import SandboxUnavailable
from app.tools.base import ToolContext
from app.tools.policy import payload_hash, preview_arguments, requires_approval
from app.tools.registry import _redact_content
from app.tools.workspace import make_workspace_tools
from tests.fake_runner import FakeRunner


def ctx(**config: Any) -> ToolContext:
    return ToolContext(
        sec=SecurityContext(
            organization_id=uuid.uuid4(),
            owner_user_id=uuid.uuid4(),
            scopes=frozenset(),
            token_id="t",
        ),
        run_id=uuid.uuid4(),
        agent_id=uuid.uuid4(),
        conversation_id=None,
        task_id=None,
        config=config,
    )


# ------------------------------------------------------------- política


@pytest.mark.parametrize(
    ("risk", "autonomy", "asks"),
    [
        (RiskLevel.READ, "assistant", False),
        (RiskLevel.DRAFT, "assisted", False),
        (RiskLevel.WRITE, "assistant", True),
        (RiskLevel.WRITE, "assisted", True),
        (RiskLevel.WRITE, "controlled_autonomous", False),
        (RiskLevel.DESTRUCTIVE, "controlled_autonomous", True),
        (RiskLevel.DESTRUCTIVE, "proactive", False),
        (RiskLevel.EXTERNAL_IRREVERSIBLE, "proactive", True),
        (RiskLevel.WRITE, "desconhecida", True),
        (RiskLevel.READ, "desconhecida", False),
    ],
)
def test_approval_table(risk: RiskLevel, autonomy: str, asks: bool) -> None:
    assert requires_approval(risk, autonomy) is asks


def test_payload_hash_changes_with_any_field() -> None:
    run = uuid.uuid4()
    base = {"tool": "fs_write", "version": "1", "arguments": {"path": "a", "content": "x"},
            "run_id": run, "tool_call_id": "c1"}  # fmt: skip
    h = payload_hash(**base)  # type: ignore[arg-type]
    assert len(h) == 64
    # Ordem das chaves não importa; qualquer valor diferente muda o hash.
    same = {**base, "arguments": {"content": "x", "path": "a"}}
    assert payload_hash(**same) == h  # type: ignore[arg-type]
    for key, value in [
        ("tool", "fs_edit"),
        ("version", "2"),
        ("arguments", {"path": "a", "content": "y"}),
        ("run_id", uuid.uuid4()),
        ("tool_call_id", "c2"),
    ]:
        assert payload_hash(**{**base, key: value}) != h  # type: ignore[arg-type]


def test_preview_shows_content_but_audit_hides_it() -> None:
    args = {"path": "notas.md", "content": "linha\n" * 10, "url": "https://u:s@a.com/x?token=1"}
    preview = preview_arguments(args)
    assert preview["content"] == args["content"]
    assert preview["url"] == "https://a.com/x"
    long = preview_arguments({"content": "x" * 5000})["content"]
    assert long.startswith("x" * 4000) and long.endswith("[+1000]")
    audit = _redact_content(args)
    assert audit["content"] == "[60 caracteres]" and audit["path"] == "notas.md"


# ---------------------------------------------------------- ferramentas


async def test_write_read_edit_list_delete_roundtrip() -> None:
    fake = FakeRunner()
    tools = make_workspace_tools(fake.client())
    c = ctx()
    out = await tools["fs_write"]({"path": "notas.md", "content": "um\ndois\n"}, c)
    assert "criado" in out.content
    out = await tools["fs_write"]({"path": "notas.md", "content": "um\ndois\n"}, c)
    assert "substituído" in out.content
    await tools["fs_edit"]({"path": "notas.md", "old_text": "dois", "new_text": "2"}, c)
    assert (await tools["fs_read"]({"path": "notas.md"}, c)).content == "um\n2\n"
    listing = await tools["fs_list"]({}, c)
    assert listing.content == "notas.md (5 B)"
    await tools["fs_delete"]({"path": "notas.md"}, c)
    assert (await tools["fs_list"]({}, c)).content.startswith("Pasta vazia")
    # Sempre na pasta da organização e do agente do contexto.
    assert list(fake.files) == [(str(c.sec.organization_id), str(c.agent_id))]


async def test_runner_errors_become_messages_the_model_can_fix() -> None:
    fake = FakeRunner()
    tools = make_workspace_tools(fake.client())
    c = ctx()
    with pytest.raises(ToolValidationError, match="não encontrado"):
        await tools["fs_read"]({"path": "nao.md"}, c)
    with pytest.raises(ToolValidationError, match="fora do workspace"):
        await tools["fs_read"]({"path": "../etc/passwd"}, c)
    await tools["fs_write"]({"path": "a.md", "content": "x x"}, c)
    with pytest.raises(ToolValidationError, match="mais de uma vez"):
        await tools["fs_edit"]({"path": "a.md", "old_text": "x", "new_text": "y"}, c)
    fake.down = True
    with pytest.raises(SandboxUnavailable):
        await tools["fs_list"]({}, c)


async def test_fs_read_cuts_long_files() -> None:
    fake = FakeRunner()
    tools = make_workspace_tools(fake.client())
    c = ctx()
    await tools["fs_write"]({"path": "grande.txt", "content": "a" * 500}, c)
    out = await tools["fs_read"]({"path": "grande.txt", "max_chars": 100}, c)
    assert out.content.startswith("a" * 100) and "cortado" in out.content
    fake.ws(c.sec.organization_id, c.agent_id)["bin"] = b"\x00\x01"
    with pytest.raises(ToolValidationError, match="não é texto"):
        await tools["fs_read"]({"path": "bin"}, c)


async def test_shell_exec_uses_agent_config_as_ceiling() -> None:
    fake = FakeRunner()
    fake.exec_result.update(exit_code=2, stdout="saída", stderr="erro", timed_out=False)
    tools = make_workspace_tools(fake.client())
    c = ctx(timeout_seconds=30, network=True, memory_mb=1024)
    out = await tools["shell_exec"]({"command": "wc -l notas.md", "timeout_seconds": 500}, c)
    assert (
        out.content.startswith("exit_code: 2") and "saída" in out.content and "erro" in out.content
    )
    _, _, sent = fake.calls[-1]
    # O modelo não passa do teto do agente; rede e memória vêm só da configuração.
    assert sent["timeout_seconds"] == 30 and sent["network"] is True and sent["memory_mb"] == 1024
    assert sent["run_id"] == str(c.run_id)

    await tools["shell_exec"]({"command": "ls"}, ctx())
    _, _, sent = fake.calls[-1]
    assert sent["timeout_seconds"] == 60 and sent["network"] is False and "memory_mb" not in sent
    with pytest.raises(ToolValidationError):
        await tools["shell_exec"]({"command": "   "}, ctx())
