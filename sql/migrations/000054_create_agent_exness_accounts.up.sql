-- the account of the Exness Trader API an agent trades (see exness_accounts):
-- an agent linked here trades Exness, the others MT5 (agent_mt5_accounts and
-- agent_accounts, kept as they were, so a link back to MT5 finds its magic
-- number and comment); real_allowed is the agent's half of the double
-- authorization of a real account; changed only with the agent stopped, flat
-- on the former venue
CREATE TABLE IF NOT EXISTS agent_exness_accounts (
    agent_id     BIGINT      PRIMARY KEY REFERENCES agents (id),
    account_id   BIGINT      NOT NULL REFERENCES exness_accounts (id),
    real_allowed BOOLEAN     NOT NULL DEFAULT FALSE,
    updated_by   TEXT        NOT NULL DEFAULT '',
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_agent_exness_accounts_account ON agent_exness_accounts (account_id);
