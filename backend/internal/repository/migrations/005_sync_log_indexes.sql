-- The dashboard reads sync_logs with ORDER BY id DESC, optionally filtered by
-- account and by failure status. The earlier indexes were ordered by
-- created_at, which no query used, and cost an index write on every audit
-- insert. Replace them with the shapes the queries actually need.

DROP INDEX IF EXISTS idx_sync_logs_user_time;
DROP INDEX IF EXISTS idx_sync_logs_status_time;

-- Covers "one account, newest first" without touching the rest of the table.
CREATE INDEX idx_sync_logs_user_id ON sync_logs(user_id, id DESC);

-- Partial indexes keep the failure view cheap: the planner can scan only the
-- rows a failure query can match, instead of the whole log.
CREATE INDEX idx_sync_logs_failures_id ON sync_logs(id DESC) WHERE status_code >= 400;
CREATE INDEX idx_sync_logs_user_failures_id ON sync_logs(user_id, id DESC) WHERE status_code >= 400;
