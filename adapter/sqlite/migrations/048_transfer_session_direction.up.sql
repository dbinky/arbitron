-- P4 T12 (migration 048, unstick 2026-11-27): session bundles ride the Phase 3 transfer endpoints (direction 'session').
-- SQLite cannot alter a CHECK constraint: rebuild transfer_sessions, keeping every 044 column.
CREATE TABLE transfer_sessions_p4 (
    token_hash     TEXT    PRIMARY KEY CHECK (length(token_hash) = 64),
    job_id         TEXT,
    generation     INTEGER,
    maintenance_operation_id TEXT,
    base_ref TEXT NOT NULL DEFAULT '',
    bundle_hash TEXT NOT NULL DEFAULT '',
    resource_key TEXT NOT NULL, resource_owner TEXT NOT NULL,
    resource_generation INTEGER NOT NULL CHECK(resource_generation >= 1),
    resource_token TEXT NOT NULL CHECK (
        length(resource_token) = 36
        AND substr(resource_token,9,1) = '-' AND substr(resource_token,14,1) = '-'
        AND substr(resource_token,19,1) = '-' AND substr(resource_token,24,1) = '-'
        AND length(replace(resource_token,'-','')) = 32
        AND replace(resource_token,'-','') NOT GLOB '*[^0-9a-fA-F]*'
        AND replace(resource_token,'-','') <> '00000000000000000000000000000000'
    ),
    runner_id      TEXT    NOT NULL,
    run_id         TEXT    NOT NULL,
    direction      TEXT    NOT NULL CHECK (direction IN ('pull', 'push', 'bundle', 'session')),
    checkpoint_ref TEXT    NOT NULL DEFAULT '',
    expires_at     TEXT    NOT NULL,
    parts          TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(parts)),
    created_at     TEXT    NOT NULL
);
INSERT INTO transfer_sessions_p4 (token_hash, job_id, generation, maintenance_operation_id, base_ref, bundle_hash, resource_key, resource_owner, resource_generation, resource_token, runner_id, run_id, direction, checkpoint_ref, expires_at, parts, created_at)
    SELECT token_hash, job_id, generation, maintenance_operation_id, base_ref, bundle_hash, resource_key, resource_owner, resource_generation, resource_token, runner_id, run_id, direction, checkpoint_ref, expires_at, parts, created_at FROM transfer_sessions;
DROP TABLE transfer_sessions;
ALTER TABLE transfer_sessions_p4 RENAME TO transfer_sessions;
CREATE INDEX idx_transfer_sessions_expiry ON transfer_sessions (expires_at);
CREATE INDEX idx_transfer_sessions_job ON transfer_sessions (job_id, generation);
