-- Site of a tool run: the site of its box when the run starts. A site's
-- survey (outils.DernierReleve…) reads the scans run on that site, not
-- those of the boxes that are there now: a box moved elsewhere leaves its
-- scans on the old site, the new one starts without a survey. Set by the
-- trigger for every writer; nothing removed.
ALTER TABLE outils_executions ADD COLUMN site_id INTEGER REFERENCES sites (id);
CREATE INDEX outils_executions_site ON outils_executions (site_id, type, fini_le);

-- Past runs: the box's site at lance_le in boitier_sites; without a history
-- row covering that date, the box's current site (what was shown so far).
UPDATE outils_executions SET site_id = CASE
	WHEN EXISTS (SELECT 1 FROM boitier_sites h WHERE h.boitier_id = outils_executions.boitier_id
		AND h.du <= outils_executions.lance_le AND (h.au IS NULL OR outils_executions.lance_le < h.au))
	THEN (SELECT h.site_id FROM boitier_sites h WHERE h.boitier_id = outils_executions.boitier_id
		AND h.du <= outils_executions.lance_le AND (h.au IS NULL OR outils_executions.lance_le < h.au)
		ORDER BY h.du DESC LIMIT 1)
	ELSE (SELECT b.site_id FROM boitiers b WHERE b.id = outils_executions.boitier_id)
END;

CREATE TRIGGER outils_executions_site AFTER INSERT ON outils_executions WHEN NEW.site_id IS NULL
BEGIN
	UPDATE outils_executions SET site_id = (SELECT site_id FROM boitiers WHERE id = NEW.boitier_id) WHERE id = NEW.id;
END;
