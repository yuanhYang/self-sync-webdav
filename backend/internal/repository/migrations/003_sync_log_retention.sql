ALTER TABLE sync_logs ADD COLUMN aborted INTEGER CHECK(aborted IN (0, 1));
CREATE INDEX idx_sync_logs_created_time ON sync_logs(created_at);
