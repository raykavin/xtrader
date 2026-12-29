-- the record of the accounts of the Exness Trader API, never deleted and never
-- holding a secret: an account created, changed (previous and next, the
-- private key only as set or not), deleted, imported, linked to an agent or
-- unlinked, or tested; by whom (requested_by, user_id) and why
CREATE TABLE IF NOT EXISTS exness_account_events (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    account_id   BIGINT      REFERENCES exness_accounts (id) ON DELETE SET NULL,
    agent_id     BIGINT      REFERENCES agents (id),
    kind         TEXT        NOT NULL CHECK (kind IN ('created', 'changed', 'deleted', 'imported', 'linked',
                                                      'unlinked', 'tested')),
    requested_by TEXT        NOT NULL DEFAULT '',
    user_id      BIGINT      REFERENCES users (id),
    reason       TEXT        NOT NULL DEFAULT '',
    previous     JSONB,
    next         JSONB
);
CREATE INDEX IF NOT EXISTS idx_exness_account_events_account ON exness_account_events (account_id, id);
