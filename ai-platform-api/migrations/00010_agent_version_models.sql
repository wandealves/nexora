-- +goose Up
-- A versão publicada é o que o engine executa; os modelos dela não podem
-- sumir só porque o rascunho passou a usar outro. Antes, só agents (o
-- rascunho) protegia o modelo contra exclusão.
-- draft_revision registra de qual revisão do rascunho a versão saiu, para
-- saber se há alterações não publicadas.
ALTER TABLE agent_versions
  ADD COLUMN model_id          uuid,
  ADD COLUMN fallback_model_id uuid,
  ADD COLUMN draft_revision    integer;

-- Nenhuma versão foi publicada antes desta migração (a API não publicava),
-- então as colunas já podem ser obrigatórias.
ALTER TABLE agent_versions
  ALTER COLUMN model_id SET NOT NULL,
  ALTER COLUMN draft_revision SET NOT NULL,
  ADD CONSTRAINT agent_versions_model_fk
    FOREIGN KEY (model_id, organization_id) REFERENCES ai_models (id, organization_id),
  ADD CONSTRAINT agent_versions_fallback_model_fk
    FOREIGN KEY (fallback_model_id, organization_id) REFERENCES ai_models (id, organization_id);

CREATE INDEX agent_versions_model_idx ON agent_versions (model_id);
CREATE INDEX agent_versions_fallback_model_idx ON agent_versions (fallback_model_id);

-- +goose Down
DROP INDEX IF EXISTS agent_versions_fallback_model_idx;
DROP INDEX IF EXISTS agent_versions_model_idx;
ALTER TABLE agent_versions
  DROP CONSTRAINT IF EXISTS agent_versions_fallback_model_fk,
  DROP CONSTRAINT IF EXISTS agent_versions_model_fk,
  DROP COLUMN IF EXISTS draft_revision,
  DROP COLUMN IF EXISTS fallback_model_id,
  DROP COLUMN IF EXISTS model_id;
