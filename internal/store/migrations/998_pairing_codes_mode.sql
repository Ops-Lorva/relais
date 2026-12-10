-- Mode of the agent a pairing code is for: 'lite' (agentproto.ModeLite) or
-- '' for a box. The gateway refuses a code to an agent of the other mode.
ALTER TABLE codes_appairage ADD COLUMN mode TEXT NOT NULL DEFAULT '';
