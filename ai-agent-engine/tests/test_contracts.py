from datetime import UTC, datetime
from uuid import uuid4

import pytest
from pydantic import ValidationError

from app.contracts import (
    MVP_ALLOWED_RISKS,
    TERMINAL_RUN_STATUSES,
    ExecutionContext,
    Limits,
    ProviderRateLimited,
    ProviderUnavailable,
    RiskLevel,
    RunStatus,
    SecurityContext,
    ToolDefinition,
)


def test_mvp_only_allows_read_and_draft_tools() -> None:
    assert frozenset({RiskLevel.READ, RiskLevel.DRAFT}) == MVP_ALLOWED_RISKS


def test_terminal_statuses() -> None:
    assert RunStatus.RUNNING not in TERMINAL_RUN_STATUSES
    assert {RunStatus.SUCCEEDED, RunStatus.FAILED} <= TERMINAL_RUN_STATUSES


def test_execution_context_is_immutable() -> None:
    ctx = ExecutionContext(
        run_id=uuid4(),
        agent_id=uuid4(),
        agent_version_id=uuid4(),
        conversation_id=None,
        security=SecurityContext(
            organization_id=uuid4(),
            owner_user_id=uuid4(),
            scopes=frozenset(),
            token_id="jti",  # noqa: S106
        ),
        limits=Limits(),
        deadline=datetime.now(UTC),
        correlation_id="corr",
    )
    with pytest.raises(ValidationError):
        ctx.security.organization_id = uuid4()  # type: ignore[misc]


@pytest.mark.parametrize("name", ["Http_Get", "1tool", "a", "tool-name"])
def test_tool_name_pattern(name: str) -> None:
    with pytest.raises(ValidationError):
        ToolDefinition(
            name=name,
            version="1",
            description="",
            input_schema={},
            risk=RiskLevel.READ,
            idempotent=True,
        )


def test_retryable_provider_errors() -> None:
    assert ProviderUnavailable().retryable
    err = ProviderRateLimited(retry_after_seconds=2)
    assert err.retryable and err.retry_after_seconds == 2
