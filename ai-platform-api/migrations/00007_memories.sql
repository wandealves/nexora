-- +goose Up
CREATE TYPE memory_type AS ENUM ('conversation', 'semantic');
CREATE TYPE memory_sensitivity AS ENUM ('public', 'internal', 'confidential');

-- Dimensão do embedding: 1024 (ex.: bge-m3, multilíngue, roda no Ollama).
-- Pendente de benchmark em português (spec do engine, seção 19, item 5).
-- Trocar de modelo/dimensão exige nova migração e reindexação.
CREATE TABLE memories (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  agent_id         uuid,
  type             memory_type NOT NULL DEFAULT 'semantic',
  content          text NOT NULL CHECK (length(content) BETWEEN 1 AND 8000),
  content_hash     bytea NOT NULL,
  embedding        vector(1024),
  embedding_model  text,
  source           text NOT NULL,
  confidence       real NOT NULL DEFAULT 1 CHECK (confidence BETWEEN 0 AND 1),
  sensitivity      memory_sensitivity NOT NULL DEFAULT 'internal',
  expires_at       timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (agent_id, organization_id) REFERENCES agents (id, organization_id) ON DELETE CASCADE
);
CREATE INDEX memories_scope_idx ON memories (organization_id, owner_user_id, agent_id);
-- Deduplicação por escopo (agent_id nulo conta como escopo do usuário).
CREATE UNIQUE INDEX memories_dedup_idx
  ON memories (organization_id, owner_user_id, coalesce(agent_id, '00000000-0000-0000-0000-000000000000'::uuid), content_hash);
CREATE INDEX memories_embedding_idx ON memories USING hnsw (embedding vector_cosine_ops);

CREATE TRIGGER memories_updated_at BEFORE UPDATE ON memories FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down
DROP TABLE IF EXISTS memories;
DROP TYPE IF EXISTS memory_sensitivity;
DROP TYPE IF EXISTS memory_type;
