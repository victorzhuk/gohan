-- +goose Up
-- Per-run notice endpoint override carried in the outbox.
ALTER TABLE run_notice ADD COLUMN IF NOT EXISTS endpoint text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE run_notice DROP COLUMN IF EXISTS endpoint;
