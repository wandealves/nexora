-- +goose Up
-- Credenciais criptografadas pela aplicação (AES-256-GCM). A chave vem do
-- ambiente e é identificada por key_id para permitir rotação. O texto claro
-- nunca é gravado. Substituível por um vault externo sem mudar as referências.
CREATE TABLE credentials (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  kind             text NOT NULL CHECK (kind IN ('api_key')),
  key_id           text NOT NULL,
  nonce            bytea NOT NULL,
  ciphertext       bytea NOT NULL,
  revoked_at       timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, organization_id)
);
CREATE INDEX credentials_org_owner_idx ON credentials (organization_id, owner_user_id);

CREATE TYPE provider_type AS ENUM ('openai_compatible', 'ollama');

CREATE TABLE ai_providers (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  name             text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  type             provider_type NOT NULL,
  base_url         text NOT NULL,
  credential_id    uuid,
  timeout_seconds  integer NOT NULL DEFAULT 60 CHECK (timeout_seconds BETWEEN 1 AND 600),
  last_test        jsonb,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, organization_id),
  FOREIGN KEY (credential_id, organization_id) REFERENCES credentials (id, organization_id)
);
CREATE INDEX ai_providers_org_owner_idx ON ai_providers (organization_id, owner_user_id, created_at DESC);

CREATE TABLE ai_models (
  id                      uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id         uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id           uuid NOT NULL REFERENCES users (id),
  provider_id             uuid NOT NULL,
  name                    text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
  display_name            text NOT NULL DEFAULT '',
  capabilities            jsonb NOT NULL,
  input_price_per_mtok    numeric(14, 6) NOT NULL DEFAULT 0 CHECK (input_price_per_mtok >= 0),
  output_price_per_mtok   numeric(14, 6) NOT NULL DEFAULT 0 CHECK (output_price_per_mtok >= 0),
  enabled                 boolean NOT NULL DEFAULT true,
  created_at              timestamptz NOT NULL DEFAULT now(),
  updated_at              timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, organization_id),
  UNIQUE (provider_id, name),
  FOREIGN KEY (provider_id, organization_id) REFERENCES ai_providers (id, organization_id) ON DELETE CASCADE
);
CREATE INDEX ai_models_org_owner_idx ON ai_models (organization_id, owner_user_id);

CREATE TRIGGER credentials_updated_at BEFORE UPDATE ON credentials FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER ai_providers_updated_at BEFORE UPDATE ON ai_providers FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER ai_models_updated_at BEFORE UPDATE ON ai_models FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down
DROP TABLE IF EXISTS ai_models;
DROP TABLE IF EXISTS ai_providers;
DROP TYPE IF EXISTS provider_type;
DROP TABLE IF EXISTS credentials;
