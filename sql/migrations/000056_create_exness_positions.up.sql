-- the positions of the accounts of the Exness Trader API the agents opened,
-- as the agents tell them (their outbox): the API carries no magic number nor
-- comment on a position, so this is what tells an agent's positions apart
-- from the manual ones and from the other agents', eg: to close them with the
-- agent stopped. The account and the position as the API numbers them (text,
-- never truncated); pair and side; the pending order that opened it, if any;
-- the idempotency key of the request that did; opened and closed (null while
-- open, as the agent last told it)
CREATE TABLE IF NOT EXISTS exness_positions (
    account_number TEXT        NOT NULL,
    position_id    TEXT        NOT NULL,
    agent_id       BIGINT      NOT NULL REFERENCES agents (id),
    pair           TEXT        NOT NULL,
    side           TEXT        NOT NULL CHECK (side IN ('buy', 'sell')),
    order_id       TEXT        NOT NULL DEFAULT '',
    request_key    TEXT        NOT NULL DEFAULT '',
    opened_at      TIMESTAMPTZ NOT NULL,
    closed_at      TIMESTAMPTZ,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (account_number, position_id)
);
CREATE INDEX IF NOT EXISTS idx_exness_positions_agent ON exness_positions (agent_id, closed_at);
