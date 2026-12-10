-- Terminal sessions left open by a hub stopped abruptly: at
-- startup, fin receives an estimated time and interrompue goes to 1.
-- The recording is then truncated; it stays readable up to the last
-- complete block.

ALTER TABLE sessions_terminal ADD COLUMN interrompue INTEGER NOT NULL DEFAULT 0;
