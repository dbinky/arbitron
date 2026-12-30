-- When the run's workspace expired; NULL while it has not. Permanent: only the
-- expiry sweep writes it, once. The run tree is walked over idx_instances_parent
-- (018) and the primary key, so no new index is needed.
ALTER TABLE instances ADD COLUMN workspace_expired_at TEXT;

-- The notice given before the first deletion, and the limit it covered.
CREATE TABLE workspace_expiry_notice (
    singleton      INTEGER PRIMARY KEY CHECK (singleton = 1),
    noticed_at     TEXT NOT NULL,
    retention_days INTEGER NOT NULL CHECK (retention_days > 0)
);
