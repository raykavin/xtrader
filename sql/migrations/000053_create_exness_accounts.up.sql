-- the accounts of the Exness Trader API, set on the dashboard (Configurações >
-- Contas de negociação): the number of the trading account (account_number, a
-- decimal UInt64 kept as text, never truncated), the Gateway of its discovery
-- (one of the DNS Hostnames of the API Management of Exness, HTTPS only), the
-- identifier of its API key (api_key, exnsk-..., public) and its Ed25519
-- private key (encrypted, never shown again), whether it may trade real
-- (allow_real, the account's half of the double authorization) or trade at
-- all (read_only); kind (demo or real) and currency as the API confirmed them,
-- checked_at the last time it did and check_error why it couldn't; updated_by
-- who changed it last. No terminal and no session: an agent linked to it (see
-- agent_exness_accounts) connects to the API itself
CREATE TABLE IF NOT EXISTS exness_accounts (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name           TEXT        NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    account_number TEXT        NOT NULL CHECK (account_number ~ '^[1-9][0-9]{0,19}$'),
    gateway        TEXT        NOT NULL CHECK (gateway ~ '^https://[^/?#@]+/?$'),
    api_key        TEXT        NOT NULL CHECK (api_key ~ '^exnsk-[^[:space:]]+$'),
    private_key    BYTEA,      -- encrypted
    allow_real     BOOLEAN     NOT NULL DEFAULT FALSE,
    read_only      BOOLEAN     NOT NULL DEFAULT FALSE,
    kind           TEXT        NOT NULL DEFAULT '' CHECK (kind IN ('', 'demo', 'real')),
    currency       TEXT        NOT NULL DEFAULT '',
    checked_at     TIMESTAMPTZ,
    check_error    TEXT        NOT NULL DEFAULT '',
    updated_by     TEXT        NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_exness_accounts_name ON exness_accounts (lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS idx_exness_accounts_number ON exness_accounts (account_number);
