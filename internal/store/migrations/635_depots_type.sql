-- Type of a drop (relais_deposer --type, red team J6): a running
-- or startup drop is a configuration, downloaded from the tracking of
-- the execution with the right and the log of the clear-text download
-- of a configuration. NULL: drop without a type. Additive migration; the
-- earlier drops take the type of the configuration they
-- created, or of that of the box with the same content (drop identical to the
-- previous one).
ALTER TABLE depots ADD COLUMN type TEXT CHECK (type IN ('running', 'startup', 'autre'));
UPDATE depots SET type = (SELECT c.type FROM configs c WHERE c.boitier_id = depots.boitier_id
	AND ((c.execution_id = depots.execution_id AND c.nom = depots.nom) OR c.sha256 = depots.sha256)
	ORDER BY (c.execution_id = depots.execution_id AND c.nom = depots.nom) DESC, c.id DESC LIMIT 1)
WHERE type IS NULL;
