-- Une seule capture gardée par exécution d'outil et par boîtier : deux
-- dépôts concurrents d'une même exécution ne passent plus tous les deux
-- (le second est refusé en 409). Les doublons éventuels déjà en base sont
-- gardés, leur outil_id suffixé de « #doublon-<id> » : aucune ligne
-- retirée.
UPDATE captures SET outil_id = outil_id || '#doublon-' || id
	WHERE outil_id IS NOT NULL
	AND id NOT IN (SELECT MIN(id) FROM captures WHERE outil_id IS NOT NULL GROUP BY outil_id, boitier_id);
CREATE UNIQUE INDEX captures_outil_boitier ON captures (outil_id, boitier_id);
