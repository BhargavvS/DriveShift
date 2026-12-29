-- migration_outbox.updated_at: the FR10 publisher stamps it on every claim /
-- publish / failure transition and uses it for stale-PUBLISHING recovery
-- (queue.Publisher.poll). The column was missing from 001, so every poll
-- failed with SQLSTATE 42703.
ALTER TABLE migration_outbox
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();
