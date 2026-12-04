-- Stockage de l'équipement distant (jalon 6, tâche 3) : une lecture =
-- une exécution. Les lignes @stockage et @fichier arrivent par parties
-- (execution.donnees) à des secondes différentes : la lecture qui fait foi
-- est l'ensemble des lignes de la dernière exécution lue, toutes parties
-- comprises. Migration additive ; les lignes antérieures (sans
-- execution_id) restent.
ALTER TABLE stockages ADD COLUMN execution_id TEXT;
ALTER TABLE equipement_fichiers ADD COLUMN execution_id TEXT;
CREATE INDEX stockages_execution ON stockages (equipement_id, execution_id);
CREATE INDEX equipement_fichiers_execution ON equipement_fichiers (equipement_id, execution_id);
