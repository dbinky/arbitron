ALTER TABLE node_retry_progress ADD COLUMN budget INTEGER NULL;
ALTER TABLE node_retry_progress ADD COLUMN reopened INTEGER NOT NULL DEFAULT 0;
