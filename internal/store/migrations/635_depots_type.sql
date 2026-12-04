-- Type d'un dépôt (relais_deposer --type, red team J6) : un dépôt running
-- ou startup est une configuration, téléchargée depuis le suivi de
-- l'exécution avec le droit et le journal du téléchargement en clair
-- d'une configuration. NULL : dépôt sans type. Migration additive ; les
-- dépôts antérieurs prennent le type de la configuration qu'ils ont
-- créée, ou de celle du boîtier de même contenu (dépôt identique au
-- précédent).
ALTER TABLE depots ADD COLUMN type TEXT CHECK (type IN ('running', 'startup', 'autre'));
UPDATE depots SET type = (SELECT c.type FROM configs c WHERE c.boitier_id = depots.boitier_id
	AND ((c.execution_id = depots.execution_id AND c.nom = depots.nom) OR c.sha256 = depots.sha256)
	ORDER BY (c.execution_id = depots.execution_id AND c.nom = depots.nom) DESC, c.id DESC LIMIT 1)
WHERE type IS NULL;
