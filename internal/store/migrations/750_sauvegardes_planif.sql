-- Refonte 0.7 : la sauvegarde du hub se planifie par rythme, heure, jour
-- ou expression cron (réglage sauvegarde_planif, JSON lu par
-- internal/sauvegardes, Planif). L'intervalle en heures de la 0.6
-- (sauvegarde_intervalle_h) est gardé tel quel et traduit ici :
--   0 → jamais ; 1 → toutes les heures ; 6 et 12 → toutes les 6 ou 12 h
--   à partir de 03:00 ; 24 → chaque jour à 03:00 ;
--   multiple de 24 (k jours) → cron « 0 3 */k * * » ;
--   autre valeur N → cron « 0 */N * * * » : exact pour un diviseur de 24
--   (2, 3, 4, 8), approché sinon (l'ancien intervalle courait depuis la
--   dernière archive, sans heure fixe).
-- Une valeur illisible ou absente n'écrit rien : la planification par
-- défaut (chaque jour à 03:00) vaut l'ancien défaut de 24 h. Aucune ligne
-- existante ne change.

INSERT INTO reglages (cle, valeur, chiffre)
SELECT 'sauvegarde_planif',
	CASE
		WHEN n = 0 THEN json_object('rythme', 'jamais')
		WHEN n = 1 THEN json_object('rythme', 'heure')
		WHEN n = 6 THEN json_object('rythme', '6h', 'heure', '03:00')
		WHEN n = 12 THEN json_object('rythme', '12h', 'heure', '03:00')
		WHEN n = 24 THEN json_object('rythme', 'jour', 'heure', '03:00')
		WHEN n % 24 = 0 THEN json_object('rythme', 'cron', 'cron', '0 3 */' || (n / 24) || ' * *')
		ELSE json_object('rythme', 'cron', 'cron', '0 */' || n || ' * * *')
	END,
	0
FROM (SELECT CAST(CAST(valeur AS TEXT) AS INTEGER) AS n FROM reglages
	WHERE cle = 'sauvegarde_intervalle_h'
		AND CAST(valeur AS TEXT) <> ''
		AND CAST(valeur AS TEXT) NOT GLOB '*[^0-9]*'
		AND length(CAST(valeur AS TEXT)) <= 4)
WHERE NOT EXISTS (SELECT 1 FROM reglages WHERE cle = 'sauvegarde_planif');
