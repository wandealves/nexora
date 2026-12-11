-- +goose Up
CREATE TYPE conversation_status AS ENUM ('active', 'archived');
CREATE TYPE message_role AS ENUM ('user', 'assistant', 'tool');

CREATE TABLE conversations (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  workspace_id     uuid NOT NULL,
  agent_id         uuid NOT NULL,
  title            text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
  status           conversation_status NOT NULL DEFAULT 'active',
  last_message_at  timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, organization_id),
  FOREIGN KEY (workspace_id, organization_id) REFERENCES workspaces (id, organization_id),
  FOREIGN KEY (agent_id, organization_id) REFERENCES agents (id, organization_id)
);
CREATE INDEX conversations_org_owner_idx
  ON conversations (organization_id, owner_user_id, last_message_at DESC NULLS LAST);

CREATE TABLE messages (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  owner_user_id    uuid NOT NULL REFERENCES users (id),
  conversation_id  uuid NOT NULL,
  role             message_role NOT NULL,
  content          text NOT NULL DEFAULT '',
  tool_calls       jsonb,
  tool_call_id     text,
  run_id           uuid,
  correlation_id   text,
  created_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, organization_id),
  FOREIGN KEY (conversation_id, organization_id) REFERENCES conversations (id, organization_id) ON DELETE CASCADE
);
CREATE INDEX messages_conversation_idx ON messages (organization_id, conversation_id, id);

CREATE TRIGGER conversations_updated_at BEFORE UPDATE ON conversations FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down
DROP TABLE IF EXISTS messages;
DROP TABLE IF EXISTS conversations;
DROP TYPE IF EXISTS message_role;
DROP TYPE IF EXISTS conversation_status;
