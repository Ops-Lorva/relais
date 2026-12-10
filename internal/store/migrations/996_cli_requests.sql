-- Command requests of an API key on a site's device, through a box (MCP
-- step 3, clirequests package). Nothing is deleted: a request ends in a
-- final state. commands: sealed JSON array, the lines as the AI typed them
-- (they may hold a value); commands_shown: the same scrubbed, for the
-- pages and the journal; classification: JSON [{line, class, reason}]
-- (cliguard.Verdict); class: the batch's. mode: the key's mode when the
-- request was made ('approval' or 'go'). decided_by, decided_at: who
-- approved or refused it. output: sealed, already scrubbed. timeout: per
-- command, in seconds (0: the default). accept_prompts: the AI asked that
-- confirmations and defaults be answered (after a human's approval or in
-- Go mode only).
CREATE TABLE cli_requests (
	id             TEXT PRIMARY KEY,
	user_id        INTEGER NOT NULL REFERENCES utilisateurs (id),
	api_key_id     INTEGER NOT NULL REFERENCES cles_api (id),
	site_id        INTEGER NOT NULL REFERENCES sites (id),
	box_id         INTEGER NOT NULL REFERENCES boitiers (id),
	equipment_id   INTEGER NOT NULL REFERENCES site_equipements (id),
	address        TEXT NOT NULL,
	connection     TEXT NOT NULL,
	credential_id  INTEGER NOT NULL REFERENCES identifiants (id),
	platform       TEXT NOT NULL,
	commands       BLOB NOT NULL,
	commands_shown TEXT NOT NULL,
	classification TEXT NOT NULL,
	class          TEXT NOT NULL CHECK (class IN ('read_only', 'approval', 'hard')),
	mode           TEXT NOT NULL CHECK (mode IN ('approval', 'go')),
	purpose        TEXT NOT NULL DEFAULT '',
	include        TEXT NOT NULL DEFAULT '',
	timeout        INTEGER NOT NULL DEFAULT 0 CHECK (timeout BETWEEN 0 AND 120),
	accept_prompts INTEGER NOT NULL DEFAULT 0 CHECK (accept_prompts IN (0, 1)),
	status         TEXT NOT NULL CHECK (status IN ('pending', 'approved', 'refused', 'expired', 'cancelled', 'running', 'done', 'failed')),
	needs_approval INTEGER NOT NULL CHECK (needs_approval IN (0, 1)),
	created_at     INTEGER NOT NULL,
	expires_at     INTEGER,
	decided_by     INTEGER REFERENCES utilisateurs (id),
	decided_at     INTEGER,
	started_at     INTEGER,
	finished_at    INTEGER,
	output         BLOB,
	truncated      INTEGER NOT NULL DEFAULT 0,
	error          TEXT,
	session_id     INTEGER REFERENCES sessions_terminal (id)
);
CREATE INDEX cli_requests_pending ON cli_requests (status, site_id) WHERE status = 'pending';
CREATE INDEX cli_requests_user ON cli_requests (user_id, created_at);
