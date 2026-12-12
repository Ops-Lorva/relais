-- Web sessions made attributable: the client's address and its user
-- agent (bounded) at the opening, and the last activity, written at most
-- once a minute (an open WebSocket counts). A session without activity
-- for two hours ends; NULL (a session opened before this migration) is
-- set at its next request.

ALTER TABLE sessions_web ADD COLUMN client_address TEXT;
ALTER TABLE sessions_web ADD COLUMN user_agent TEXT;
ALTER TABLE sessions_web ADD COLUMN last_seen_at INTEGER;
