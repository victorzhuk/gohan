-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stamp_notes_write() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    explicit timestamptz;
BEGIN
    explicit := nullif(current_setting('gohan.notes_written_at', true), '');
    IF explicit IS NOT NULL THEN
        NEW.written_at := explicit;
    ELSE
        NEW.written_at := clock_timestamp();
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
ALTER TABLE session_erased ADD COLUMN generation text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE session_erased DROP COLUMN generation;
