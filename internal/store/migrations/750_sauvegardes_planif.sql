-- Refonte 0.7 : la sauvegarde du hub se planifie par rythme, heure, jour
-- ou expression cron (réglage sauvegarde_planif, JSON lu par
-- internal/sauvegardes, Planif). L'intervalle en heures de la 0.6
-- (sauvegarde_intervalle_h) est gardé tel quel et traduit ici, comme
-- planifDepuisIntervalle (internal/sauvegardes/planif.go). L'ancien
-- intervalle courait depuis la dernière archive, sans heure fixe ; un
-- diviseur de 24 garde son rythme exact, un multiple de 24 devient « tous
-- les k jours » à 03:00, toute autre valeur prend le rythme pris en charge
-- le plus proche SANS JAMAIS ESPACER DAVANTAGE (mieux vaut sauvegarder plus
-- souvent que moins) :
--
--   N (h)            rythme                         écart maximal
--   0                jamais                         —
--   1                toutes les heures              1 h
--   2, 3             cron « 0 */2 » ou « 0 */3 »    2 h, 3 h
--   4, 5             cron « 0 */4 * * * »           4 h
--   6, 7             toutes les 6 h dès 03:00       6 h
--   8 à 11           cron « 0 */8 * * * »           8 h
--   12 à 23          toutes les 12 h dès 03:00      12 h
--   24 à 47          chaque jour à 03:00            24 h
--   48 et plus       cron « 0 3 */k * * », k = N/24 (division entière) :
--                    jours 1, 1+k… du mois ; le changement de mois ne
--                    rallonge jamais l'écart (le 1er tire toujours) ;
--                    k ≥ 31 : le 1er de chaque mois, au plus 31 jours
--
-- Exemples : 5 → toutes les 4 h ; 25 et 36 → chaque jour ; 72 → tous les
-- 3 jours ; 168 → « 0 3 */7 * * ».
-- Une valeur illisible ou absente n'écrit rien : la planification par
-- défaut (chaque jour à 03:00) vaut l'ancien défaut de 24 h. Aucune ligne
-- existante ne change.

INSERT INTO reglages (cle, valeur, chiffre)
SELECT 'sauvegarde_planif',
	CASE
		WHEN n = 0 THEN json_object('rythme', 'jamais')
		WHEN n >= 48 THEN json_object('rythme', 'cron', 'cron', '0 3 */' || (n / 24) || ' * *')
		WHEN n >= 24 THEN json_object('rythme', 'jour', 'heure', '03:00')
		WHEN n >= 12 THEN json_object('rythme', '12h', 'heure', '03:00')
		WHEN n >= 8 THEN json_object('rythme', 'cron', 'cron', '0 */8 * * *')
		WHEN n >= 6 THEN json_object('rythme', '6h', 'heure', '03:00')
		WHEN n >= 4 THEN json_object('rythme', 'cron', 'cron', '0 */4 * * *')
		WHEN n >= 3 THEN json_object('rythme', 'cron', 'cron', '0 */3 * * *')
		WHEN n >= 2 THEN json_object('rythme', 'cron', 'cron', '0 */2 * * *')
		ELSE json_object('rythme', 'heure')
	END,
	0
FROM (SELECT CAST(CAST(valeur AS TEXT) AS INTEGER) AS n FROM reglages
	WHERE cle = 'sauvegarde_intervalle_h'
		AND CAST(valeur AS TEXT) <> ''
		AND CAST(valeur AS TEXT) NOT GLOB '*[^0-9]*'
		AND length(CAST(valeur AS TEXT)) <= 4)
WHERE NOT EXISTS (SELECT 1 FROM reglages WHERE cle = 'sauvegarde_planif');
