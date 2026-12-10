-- Storage of the remote device (milestone 6, task 3): one read =
-- one execution. The @stockage and @fichier rows arrive in parts
-- (execution.donnees) at different seconds: the authoritative read
-- is the set of rows of the last read execution, all parts
-- included. Additive migration; the earlier rows (without
-- execution_id) stay.
ALTER TABLE stockages ADD COLUMN execution_id TEXT;
ALTER TABLE equipement_fichiers ADD COLUMN execution_id TEXT;
CREATE INDEX stockages_execution ON stockages (equipement_id, execution_id);
CREATE INDEX equipement_fichiers_execution ON equipement_fichiers (equipement_id, execution_id);
