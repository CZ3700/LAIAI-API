-- One durable cursor per writer, independent of key count or flush volume.
CREATE TABLE IF NOT EXISTS key_usage_checkpoints (
    writer_id UUID PRIMARY KEY,
    last_sequence BIGINT NOT NULL CHECK (last_sequence > 0),
    written_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);
