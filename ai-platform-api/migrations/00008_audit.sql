-- +goose Up
-- Append-only: as roles da aplicação só recebem INSERT e SELECT (ver 00009).
CREATE TABLE audit_logs (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  actor_user_id    uuid REFERENCES users (id),
  actor_type       text NOT NULL CHECK (actor_type IN ('user', 'agent', 'system')),
  actor_id         text,
  action           text NOT NULL,
  resource_type    text NOT NULL,
  resource_id      text,
  outcome          text NOT NULL CHECK (outcome IN ('allowed', 'denied', 'succeeded', 'failed')),
  metadata         jsonb NOT NULL DEFAULT '{}',
  correlation_id   text,
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_org_idx ON audit_logs (organization_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS audit_logs;
