-- Per-account sign-in throttles, kept across restarts of the hub:
-- kind 'password' (failed passwords whatever the address: a delay that
-- grows up to 15 minutes) or 'second_factor' (second-factor failures,
-- failures_at the Unix seconds of those of the window: 15 minutes of
-- lockout after five). A success clears the count; the hub purges the
-- rows that no longer hold anything back. The limits per address stay in
-- memory.

CREATE TABLE auth_throttles (
	user_id      INTEGER NOT NULL REFERENCES utilisateurs (id),
	kind         TEXT NOT NULL,
	failures     INTEGER NOT NULL DEFAULT 0,
	failures_at  TEXT NOT NULL DEFAULT '',
	locked_until INTEGER NOT NULL DEFAULT 0,
	updated_at   INTEGER NOT NULL,
	PRIMARY KEY (user_id, kind)
);
