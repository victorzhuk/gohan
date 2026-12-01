-- +goose Up
CREATE TABLE session_erased (
    tenant     text  NOT NULL,
    subject    text  NOT NULL,
    session_id text  NOT NULL,
    blob_refs  jsonb NOT NULL DEFAULT '[]'::jsonb,
    PRIMARY KEY (tenant, subject, session_id)
);
CREATE TABLE run_erased (
    run_id     text NOT NULL,
    session_id text NOT NULL,
    tenant     text NOT NULL,
    PRIMARY KEY (run_id)
);
-- +goose Down
DROP TABLE run_erased;
DROP TABLE session_erased;
