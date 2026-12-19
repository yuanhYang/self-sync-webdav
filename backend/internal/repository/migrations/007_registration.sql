ALTER TABLE users ADD COLUMN email TEXT;
CREATE UNIQUE INDEX users_email_unique ON users(email) WHERE email IS NOT NULL;

CREATE TABLE registration_settings (
    id INTEGER PRIMARY KEY CHECK(id = 1),
    invite_required INTEGER NOT NULL CHECK(invite_required IN (0,1))
);
INSERT INTO registration_settings(id, invite_required) VALUES (1, 1);

CREATE TABLE registration_invites (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    digest BLOB NOT NULL UNIQUE,
    expires_at INTEGER NOT NULL,
    used_by INTEGER REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX registration_invites_expiry ON registration_invites(expires_at);
