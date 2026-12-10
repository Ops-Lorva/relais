-- MCP step 3, security audit F1: what an AI may run through a declared
-- connection is decided by a person, never by the equipment record, which
-- an API key may edit. platform: the command language of the device
-- behind the connection (cliguard.Platform); '' when none is set: nothing
-- is read-only there, every line waits for a human. credential_id: the
-- only vault credential the hub logs in with for an AI on this
-- connection; NULL: an AI cannot run anything there. Both set in the hub,
-- under elevation, on the box's page. Numbered 994 so that it sorts
-- before 995_cles_api.sql.
ALTER TABLE connexions_declarees ADD COLUMN platform TEXT NOT NULL DEFAULT ''
	CHECK (platform IN ('', 'ios', 'nxos', 'arubaos-switch', 'aos-cx', 'comware', 'linux'));
ALTER TABLE connexions_declarees ADD COLUMN credential_id INTEGER REFERENCES identifiants (id);
