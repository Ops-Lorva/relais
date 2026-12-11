-- Forgotten password: a single-use link, valid one hour, mailed to the
-- account. Only the token's hash is stored. A new request cancels the
-- account's live link (cancelled_at); nothing is deleted.

CREATE TABLE password_resets (
	token_hash   TEXT PRIMARY KEY,
	user_id      INTEGER NOT NULL REFERENCES utilisateurs (id),
	created_at   INTEGER NOT NULL,
	expires_at   INTEGER NOT NULL,
	used_at      INTEGER,
	cancelled_at INTEGER
);
CREATE INDEX password_resets_user ON password_resets (user_id);
