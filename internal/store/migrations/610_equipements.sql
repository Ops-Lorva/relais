-- Jalon 6, tâche 1 : équipements. Migration additive.

-- Exécution → équipement résolu par equipements.Ingerer. Les lignes d'une
-- exécution arrivent en plusieurs parties : la première résout
-- l'équipement et fixe lu_le, les suivantes s'y rangent (un instantané
-- couvre toutes les parties d'une exécution). boitier_id, site_id : ceux
-- de l'époque. lignes : lignes rangées, bornées à lignes.ParExecutionMax
-- sur toutes les parties. Pas de clé étrangère vers executions : les
-- lignes d'une exécution lancée hors ligne précèdent son execution.locale.
CREATE TABLE equipement_executions (
	execution_id  TEXT PRIMARY KEY,
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	boitier_id    INTEGER REFERENCES boitiers (id),
	site_id       INTEGER REFERENCES sites (id),
	lu_le         INTEGER NOT NULL,
	lignes        INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX equipement_executions_equipement ON equipement_executions (equipement_id, lu_le);

-- Ports ouverts d'un candidat du scan (« 22,23 ») : ssh, telnet ou les
-- deux dans les listes « Connexion ». NULL : inconnus (voisin, manuel).
ALTER TABLE candidats ADD COLUMN ports TEXT;
CREATE INDEX equipement_connexions_adresse ON equipement_connexions (adresse) WHERE adresse IS NOT NULL;
