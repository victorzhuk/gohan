-- +goose Up
CREATE TABLE session_message (
    session_id text   NOT NULL REFERENCES session_record(session_id) ON DELETE CASCADE,
    ordinal    bigint NOT NULL CHECK (ordinal > 0),
    message_id text   NOT NULL,
    envelope   jsonb  NOT NULL,
    PRIMARY KEY (session_id, ordinal)
);
CREATE INDEX session_message_id ON session_message (session_id, message_id);

CREATE TABLE session_message_backfill (
    session_id    text        PRIMARY KEY REFERENCES session_record(session_id) ON DELETE CASCADE,
    phase         smallint    NOT NULL DEFAULT 0 CHECK (phase BETWEEN 0 AND 2),
    next_ordinal  bigint      NOT NULL DEFAULT 1,
    reset_through bigint      NOT NULL DEFAULT 0,
    rows_expected bigint      NOT NULL DEFAULT 0,
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX session_message_backfill_pending ON session_message_backfill(phase) WHERE phase < 2;

CREATE TABLE session_message_barrier (
    singleton         boolean     PRIMARY KEY DEFAULT true CHECK (singleton),
    cutover_at        timestamptz NOT NULL,
    rows_verified     bigint      NOT NULL,
    sessions_verified bigint      NOT NULL
);

-- +goose Down
DROP TABLE session_message_barrier;
DROP TABLE session_message_backfill;
DROP TABLE session_message;
