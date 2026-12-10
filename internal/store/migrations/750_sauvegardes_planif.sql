-- 0.7 redesign: the hub's backup is scheduled by rhythm, hour, day
-- or cron expression (sauvegarde_planif setting, JSON read by
-- internal/sauvegardes, Planif). The 0.6 interval in hours
-- (sauvegarde_intervalle_h) is kept as is and translated here, like
-- planifDepuisIntervalle (internal/sauvegardes/planif.go). The old
-- interval ran from the last archive, without a fixed hour; a
-- divisor of 24 keeps its exact rhythm, a multiple of 24 becomes "every
-- k days" at 03:00, any other value takes the closest supported
-- rhythm WITHOUT EVER SPACING FURTHER APART (better to back up more
-- often than less):
--
--   N (h)            rhythm                         maximum gap
--   0                never                          —
--   1                every hour                     1 h
--   2, 3             cron "0 */2" or "0 */3"        2 h, 3 h
--   4, 5             cron "0 */4 * * *"             4 h
--   6, 7             every 6 h from 03:00           6 h
--   8 to 11          cron "0 */8 * * *"             8 h
--   12 to 23         every 12 h from 03:00          12 h
--   24 to 47         every day at 03:00             24 h
--   48 and more      cron "0 3 */k * *", k = N/24 (integer division):
--                    days 1, 1+k… of the month; the month change never
--                    lengthens the gap (the 1st always fires);
--                    k ≥ 31: the 1st of each month, at most 31 days
--
-- Examples: 5 → every 4 h; 25 and 36 → every day; 72 → every
-- 3 days; 168 → "0 3 */7 * *".
-- An unreadable or absent value writes nothing: the default
-- schedule (every day at 03:00) matches the old 24 h default. No
-- existing row changes.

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
