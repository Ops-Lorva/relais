-- Une seule liste « Ports et interfaces » par équipement : un port porte
-- une adresse comme une interface logique (interfaces, JSON). L'adresse de
-- l'équipement (adresse) reste la copie de son adresse principale, celle
-- d'une de ces lignes ; elle n'est plus saisie à part.
ALTER TABLE site_ports ADD COLUMN adresse TEXT NOT NULL DEFAULT '';
-- Panneau de brassage : un seul type, le support se choisit par port.
-- site_equipements.support n'est plus lu.
ALTER TABLE site_ports ADD COLUMN support TEXT NOT NULL DEFAULT '' CHECK (support IN ('', 'rj45', 'fibre-simplex', 'fibre-duplex'));

-- L'adresse d'un équipement qui ne figure pas parmi ses interfaces devient
-- une ligne : son port s'il n'en a qu'un, sinon une interface sans nom.
-- Les adresses d'avant la 930 (autres_adresses, interfaces encore vides)
-- sont laissées à leur reprise au démarrage du hub, qui range aussi
-- l'adresse en interface.
INSERT INTO site_ports (equipement_id, numero, face, adresse)
	SELECT e.id, 1, 'avant', e.adresse FROM site_equipements e
	WHERE e.ports = 1 AND e.adresse != ''
		AND NOT (e.autres_adresses != '' AND e.interfaces = '[]')
		AND NOT EXISTS (SELECT 1 FROM json_each(CASE WHEN json_valid(e.interfaces) THEN e.interfaces ELSE '[]' END) i
			WHERE json_extract(i.value, '$.adresse') = e.adresse)
	ON CONFLICT (equipement_id, numero, face) DO UPDATE SET adresse = excluded.adresse;
UPDATE site_equipements SET interfaces = json_insert(interfaces, '$[#]', json_object('nom', '', 'adresse', adresse))
	WHERE ports != 1 AND adresse != '' AND json_valid(interfaces)
		AND NOT (autres_adresses != '' AND interfaces = '[]')
		AND NOT EXISTS (SELECT 1 FROM json_each(interfaces) i WHERE json_extract(i.value, '$.adresse') = adresse);

-- Chaque port d'un panneau prend le support du panneau, RJ45 pour le
-- cuivre.
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 128)
INSERT INTO site_ports (equipement_id, numero, face, support)
	SELECT e.id, n.i, 'avant', CASE e.support WHEN '' THEN 'rj45' ELSE e.support END
	FROM site_equipements e JOIN n ON n.i <= e.ports
	WHERE e.type = 'panneau'
	ON CONFLICT (equipement_id, numero, face) DO UPDATE SET support = excluded.support;
