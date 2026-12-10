-- Milestone 5, task 10: updating the agent from the hub.
-- Debian architecture of the box's agent package (amd64, arm64,
-- armhf), deduced from the one announced at pairing; NULL as long as it
-- is not known.
ALTER TABLE boitiers ADD COLUMN arch TEXT;
-- Manual resumption of a stopped rollout: the earlier failures
-- no longer stop the rollout.
ALTER TABLE deploiements ADD COLUMN repris_le INTEGER;
-- Package sent to the box (agentproto.MajAgent.ID), batch (0: first
-- box, then batches of 5) and time of sending.
ALTER TABLE deploiement_boitiers ADD COLUMN maj_id INTEGER REFERENCES majs_agent (id);
ALTER TABLE deploiement_boitiers ADD COLUMN lot INTEGER;
ALTER TABLE deploiement_boitiers ADD COLUMN envoye_le INTEGER;
