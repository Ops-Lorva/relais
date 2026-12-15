-- A right opens a function, it no longer narrows what the function does
-- (internal/droits): web.libre (Web tab to a typed address) and ssh.libre
-- (declare an SSH address) leave the catalog, merged into web.ouvrir and
-- ssh.declare. A group that had one of them without the right of its
-- function receives that right, so that nobody loses an access.
--
-- Additive only: nothing is deleted nor retired, the old rows stay and
-- are ignored by the hub (droits.Connu).
INSERT INTO groupe_droits (groupe_id, droit, accorde_le)
SELECT DISTINCT g.groupe_id, m.column2, CAST(strftime('%s', 'now') AS INTEGER)
FROM groupe_droits g
JOIN (VALUES ('web.libre', 'web.ouvrir'), ('ssh.libre', 'ssh.declare')) AS m ON m.column1 = g.droit
WHERE g.retire_le IS NULL
	AND NOT EXISTS (SELECT 1 FROM groupe_droits x WHERE x.groupe_id = g.groupe_id AND x.droit = m.column2 AND x.retire_le IS NULL);
