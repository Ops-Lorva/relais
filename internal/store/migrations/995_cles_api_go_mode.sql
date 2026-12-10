-- Go mode of an API key (MCP step 3): until go_until, the commands of
-- the key that are neither read-only nor hard run without a human's
-- approval in the hub. Turned on by the key's owner from the hub, under
-- elevation; expires by itself. NULL: off. go_enabled_by, go_enabled_at:
-- who turned it on last, and when. Named after 995_cles_api.sql so that
-- it sorts after it.
ALTER TABLE cles_api ADD COLUMN go_until INTEGER;
ALTER TABLE cles_api ADD COLUMN go_enabled_by INTEGER REFERENCES utilisateurs (id);
ALTER TABLE cles_api ADD COLUMN go_enabled_at INTEGER;
