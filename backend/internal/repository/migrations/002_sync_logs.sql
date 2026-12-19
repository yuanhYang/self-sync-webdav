CREATE TABLE sync_logs (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    request_id TEXT NOT NULL,
    method TEXT NOT NULL,
    path TEXT NOT NULL,
    file_size INTEGER NOT NULL CHECK(file_size >= 0),
    status_code INTEGER NOT NULL,
    latency_ms INTEGER NOT NULL CHECK(latency_ms >= 0),
    client_ip TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX idx_sync_logs_user_time ON sync_logs(user_id, created_at DESC);
CREATE INDEX idx_sync_logs_status_time ON sync_logs(status_code, created_at DESC);
