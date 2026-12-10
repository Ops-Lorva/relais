-- 0.7 redesign: the declared connections move from the inventory to
-- connexions_declarees, the only source of the vault rule. Additive
-- migration: no source row is changed; replayed, it adds
-- nothing (NOT EXISTS, nom_lu IS NULL).
--
-- An address that hub 0.6.1 held as declared on a box still is
-- on that box, same query as executions.declarees at tag
-- hub-0.6.1: connection marked declaree of a read device (not a
-- candidate) of the box, and candidate added by hand not removed (over ssh
-- and over telnet); a declaration at the site is copied onto each
-- non-revoked box of the site. An address added to the site after this migration
-- is declared per box.
--
-- Read name: the device's name, if it is an allowed host name (like
-- invite.Propre: at most 63 characters in [A-Za-z0-9._-], first one
-- alphanumeric). Chosen name: name entered with the candidate added by
-- hand.
INSERT INTO connexions_declarees (boitier_id, type, adresse, port, nom_lu, nom_lu_le, nom_choisi, ajoutee_par, ajoutee_le)
SELECT s.boitier_id, s.type, s.adresse, s.port, MAX(s.nom_lu), MAX(s.nom_lu_le), MAX(s.nom_choisi), MAX(s.ajoutee_par),
	COALESCE(MIN(s.ajoutee_le), CAST(strftime('%s', 'now') AS INTEGER))
FROM (
	SELECT b.id AS boitier_id, c.type AS type, c.adresse AS adresse, CASE c.type WHEN 'telnet' THEN 23 ELSE 22 END AS port,
		CASE WHEN length(e.nom) BETWEEN 1 AND 63 AND e.nom GLOB '[A-Za-z0-9]*' AND e.nom NOT GLOB '*[^A-Za-z0-9._-]*' THEN e.nom END AS nom_lu,
		CASE WHEN length(e.nom) BETWEEN 1 AND 63 AND e.nom GLOB '[A-Za-z0-9]*' AND e.nom NOT GLOB '*[^A-Za-z0-9._-]*' THEN e.vu_le END AS nom_lu_le,
		NULL AS nom_choisi, NULL AS ajoutee_par, c.vu_le AS ajoutee_le
	FROM boitiers b, equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
	WHERE c.declaree = 1 AND e.candidat = 0 AND c.type IN ('ssh', 'telnet') AND IFNULL(c.adresse, '') != ''
		AND (c.boitier_id = b.id OR e.boitier_id = b.id
			OR (b.revoque_le IS NULL AND e.site_id IS NOT NULL AND e.site_id = b.site_id))
	UNION ALL
	SELECT b.id, t.type, c.adresse, CASE t.type WHEN 'telnet' THEN 23 ELSE 22 END,
		NULL, NULL, NULLIF(trim(IFNULL(c.nom, '')), ''), c.ajoute_par, c.vu_le
	FROM boitiers b, candidats c, (SELECT 'ssh' AS type UNION ALL SELECT 'telnet') t
	WHERE c.source = 'manuel' AND c.retire_le IS NULL AND c.adresse != ''
		AND (c.boitier_id = b.id OR (b.revoque_le IS NULL AND c.site_id IS NOT NULL AND c.site_id = b.site_id))
) s
WHERE NOT EXISTS (SELECT 1 FROM connexions_declarees d
	WHERE d.boitier_id = s.boitier_id AND d.type = s.type AND d.adresse = s.adresse AND d.port = s.port AND d.retiree_le IS NULL)
GROUP BY s.boitier_id, s.type, s.adresse, s.port;

-- Console linked to a device: its name becomes the console's read name
-- (ports_console.nom stays that of the adapter).
UPDATE ports_console SET
	nom_lu = (SELECT e.nom FROM equipements e
		WHERE e.boitier_id = ports_console.boitier_id AND e.port_id = ports_console.port_id AND e.candidat = 0
			AND length(e.nom) BETWEEN 1 AND 63 AND e.nom GLOB '[A-Za-z0-9]*' AND e.nom NOT GLOB '*[^A-Za-z0-9._-]*'
		ORDER BY e.vu_le DESC, e.id DESC LIMIT 1),
	nom_lu_le = (SELECT e.vu_le FROM equipements e
		WHERE e.boitier_id = ports_console.boitier_id AND e.port_id = ports_console.port_id AND e.candidat = 0
			AND length(e.nom) BETWEEN 1 AND 63 AND e.nom GLOB '[A-Za-z0-9]*' AND e.nom NOT GLOB '*[^A-Za-z0-9._-]*'
		ORDER BY e.vu_le DESC, e.id DESC LIMIT 1)
WHERE nom_lu IS NULL AND EXISTS (SELECT 1 FROM equipements e
	WHERE e.boitier_id = ports_console.boitier_id AND e.port_id = ports_console.port_id AND e.candidat = 0
		AND length(e.nom) BETWEEN 1 AND 63 AND e.nom GLOB '[A-Za-z0-9]*' AND e.nom NOT GLOB '*[^A-Za-z0-9._-]*');
