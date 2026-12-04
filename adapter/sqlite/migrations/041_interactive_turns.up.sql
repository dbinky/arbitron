-- Accepted interactive turns (arb CLI phase 2, DEP-INTERACTIVE). One row per
-- accepted message, finished once with a reply or a client-safe coded failure.
-- Capture the session identity so results survive the current node advancing.
CREATE TABLE IF NOT EXISTS interactive_turns (
    id                TEXT PRIMARY KEY,
    instance_id       TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    node_id           TEXT NOT NULL,
    node_execution_id TEXT NOT NULL,
    status            TEXT NOT NULL CHECK (status IN ('pending', 'completed', 'failed')),
    reply             TEXT,
    session_completed INTEGER NOT NULL DEFAULT 0,
    output            TEXT,
    error_code        TEXT NOT NULL DEFAULT '',
    error_message     TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    completed_at      TEXT
);

CREATE INDEX IF NOT EXISTS idx_interactive_turns_instance
    ON interactive_turns (instance_id);

CREATE INDEX IF NOT EXISTS idx_interactive_turns_status_completed
    ON interactive_turns (status, completed_at);
