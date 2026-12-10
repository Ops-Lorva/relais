-- Mode of a box: 'lite' (agentproto.ModeLite) for an agent installed on a
-- server that already has another job, '' for a full box. Recorded at the
-- pairing and at each bonjour; a lite box never goes back to ''.
ALTER TABLE boitiers ADD COLUMN mode TEXT NOT NULL DEFAULT '';
