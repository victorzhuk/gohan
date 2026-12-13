-- +goose Up
ALTER TABLE notes_record ADD COLUMN written_at timestamptz NOT NULL DEFAULT statement_timestamp();
ALTER TABLE notes_record ALTER COLUMN written_at SET DEFAULT clock_timestamp();
CREATE INDEX notes_record_retention ON notes_record (tenant, written_at);

-- Writers opened before this migration still need to renew the retention clock.
-- +goose StatementBegin
CREATE FUNCTION stamp_notes_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.written_at := clock_timestamp();
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER notes_record_stamp_write BEFORE UPDATE OF notes, version ON notes_record
    FOR EACH ROW EXECUTE FUNCTION stamp_notes_write();

-- +goose Down
DROP TRIGGER notes_record_stamp_write ON notes_record;
DROP FUNCTION stamp_notes_write();
DROP INDEX notes_record_retention;
ALTER TABLE notes_record DROP COLUMN written_at;
