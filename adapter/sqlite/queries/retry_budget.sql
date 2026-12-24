-- name: ReadRetryState :one
SELECT i.run_id AS retry_run_id, i.committed_at AS retry_committed_at,
    p.attempt AS retry_attempt, p.retry_not_before AS retry_deadline, p.exhausted AS retry_exhausted,
    p.last_execution_id AS retry_last_execution_id, p.budget AS retry_budget, p.reopened AS retry_reopened
FROM node_invocations AS i
LEFT JOIN node_retry_progress AS p ON p.invocation_id = i.id
WHERE i.id = sqlc.arg(retry_invocation_id);

-- name: ReopenRetryProgress :execrows
UPDATE node_retry_progress
SET budget = COALESCE(budget, attempt) + CAST(sqlc.arg(additional_attempts) AS INTEGER),
    reopened = reopened + 1,
    attempt = attempt + 1,
    exhausted = 0,
    retry_not_before = NULL
WHERE invocation_id = sqlc.arg(reopen_invocation_id) AND exhausted = 1
  AND EXISTS (SELECT 1 FROM node_invocations AS i
      WHERE i.id = sqlc.arg(reopen_invocation_id) AND i.committed_at IS NULL);
