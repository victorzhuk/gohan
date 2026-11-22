-- +goose Up
-- +gohan contract after-reader 11
ALTER TABLE session_record DROP COLUMN history;
-- +goose Down
ALTER TABLE session_record ADD COLUMN IF NOT EXISTS history jsonb NOT NULL DEFAULT '[]'::jsonb;
