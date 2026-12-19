CREATE TABLE quota_requests (
 id INTEGER PRIMARY KEY,
 user_id INTEGER NOT NULL REFERENCES users(id),
 target_bytes INTEGER NOT NULL CHECK(target_bytes>0),
 reason TEXT NOT NULL,
 status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','approved','rejected')),
 created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
 reviewer_id INTEGER REFERENCES users(id),
 granted_bytes INTEGER NOT NULL DEFAULT 0,
 note TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX quota_pending ON quota_requests(user_id) WHERE status='pending';
CREATE INDEX quota_latest ON quota_requests(user_id,id DESC);
CREATE INDEX sync_latest_zip ON sync_logs(user_id,id DESC)
 WHERE method IN ('GET','PUT') AND status_code IN (200,201,204) AND aborted=0 AND path GLOB '*.zip';
