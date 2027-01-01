-- +goose Up
CREATE TABLE session_workspace_cleanup (
    session_id       text   NOT NULL,
    run_id           text   NOT NULL,
    lease_generation bigint NOT NULL,
    resource_ref     text   NOT NULL,
    claimed          boolean NOT NULL DEFAULT false,
    PRIMARY KEY (session_id, run_id, lease_generation, resource_ref)
);
CREATE INDEX session_workspace_cleanup_session ON session_workspace_cleanup (session_id);
CREATE TABLE run_eviction (
    run_id     text NOT NULL,
    session_id text NOT NULL,
    claimed    boolean NOT NULL DEFAULT false,
    PRIMARY KEY (run_id)
);

-- +goose Down
DROP TABLE run_eviction;
DROP TABLE session_workspace_cleanup;
