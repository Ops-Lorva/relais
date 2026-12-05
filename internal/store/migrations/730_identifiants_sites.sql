-- Refonte 0.7 : un identifiant appartient toujours à un site ; la portée
-- « global » disparaît. Chaque global non retiré est copié dans chaque site
-- qui l'a employé (exécutions et opérations, site de l'époque), valeurs
-- scellées recopiées telles quelles (scellées sans donnée associée) ;
-- copie_de garde l'original. Les opérations en attente qui le visaient
-- pointent vers la copie de leur site. Tous les globaux reçoivent
-- archive_le : plus proposés nulle part, jamais supprimés. Un global jamais
-- employé n'est copié nulle part : il attend que l'admin le range dans un
-- site (internal/identifiants, ranger.go).

ALTER TABLE identifiants ADD COLUMN copie_de INTEGER REFERENCES identifiants (id);
ALTER TABLE identifiants ADD COLUMN archive_le INTEGER;

INSERT INTO identifiants (nom, utilisateur, mdp, enable, cle_ssh, snmp, portee, site_id, cree_par, cree_le, modifie_le, copie_de)
SELECT g.nom, g.utilisateur, g.mdp, g.enable, g.cle_ssh, g.snmp, 'site', u.site_id, g.cree_par, g.cree_le, CAST(strftime('%s', 'now') AS INTEGER), g.id
FROM identifiants g
JOIN (
	SELECT identifiant_id, site_id FROM executions WHERE identifiant_id IS NOT NULL AND site_id IS NOT NULL
	UNION
	SELECT identifiant_id, site_id FROM operations WHERE identifiant_id IS NOT NULL AND site_id IS NOT NULL
) u ON u.identifiant_id = g.id
JOIN sites s ON s.id = u.site_id
WHERE g.portee = 'global' AND g.retire_le IS NULL
	AND NOT EXISTS (SELECT 1 FROM identifiants c WHERE c.copie_de = g.id AND c.site_id = u.site_id)
ORDER BY g.id, u.site_id;

UPDATE operations SET identifiant_id = (
	SELECT c.id FROM identifiants c WHERE c.copie_de = operations.identifiant_id AND c.site_id = operations.site_id
	ORDER BY c.id LIMIT 1)
WHERE lancee_le IS NULL AND annulee_le IS NULL AND terminee_le IS NULL
	AND identifiant_id IN (SELECT id FROM identifiants WHERE portee = 'global')
	AND EXISTS (SELECT 1 FROM identifiants c WHERE c.copie_de = operations.identifiant_id AND c.site_id = operations.site_id);

UPDATE identifiants SET archive_le = CAST(strftime('%s', 'now') AS INTEGER)
WHERE portee = 'global' AND archive_le IS NULL;
