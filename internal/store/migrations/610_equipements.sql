-- Milestone 6, task 1: devices. Additive migration.

-- Execution → device resolved by equipements.Ingerer. The rows of an
-- execution arrive in several parts: the first resolves
-- the device and sets lu_le, the following ones file under it (a snapshot
-- covers all the parts of an execution). boitier_id, site_id: those
-- of the time. lignes: filed rows, bounded by lignes.ParExecutionMax
-- over all the parts. No foreign key to executions: the
-- rows of an execution launched offline precede its execution.locale.
CREATE TABLE equipement_executions (
	execution_id  TEXT PRIMARY KEY,
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	boitier_id    INTEGER REFERENCES boitiers (id),
	site_id       INTEGER REFERENCES sites (id),
	lu_le         INTEGER NOT NULL,
	lignes        INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX equipement_executions_equipement ON equipement_executions (equipement_id, lu_le);

-- Open ports of a scan candidate ("22,23"): ssh, telnet or both
-- in the "Connexion" lists. NULL: unknown (neighbour, manual).
ALTER TABLE candidats ADD COLUMN ports TEXT;
CREATE INDEX equipement_connexions_adresse ON equipement_connexions (adresse) WHERE adresse IS NOT NULL;
