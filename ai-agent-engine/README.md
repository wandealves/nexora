# ai-agent-engine

Agent Engine da Nexora (Python + FastAPI). Especificação em
[`docs/agent-engine-especificacao.md`](../docs/agent-engine-especificacao.md).

Estado atual: esqueleto. Expõe `/health` e `/ready` e define os contratos de
domínio (`app/contracts.py`); o loop de execução ainda não existe.

```bash
uv sync
uv run uvicorn app.main:app --reload --port 8090
uv run pytest
uv run ruff check . && uv run ruff format --check . && uv run mypy app tests
```

Variáveis de ambiente: veja `app/settings.py` (prefixo `ENGINE_`).
