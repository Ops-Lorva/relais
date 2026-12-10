-- Per-site rights without deletion: an unchecked site is removed (timestamped),
-- the row stays. utilisateur_sites becomes a view of the current rights,
-- so that the existing readers (auth) have nothing to change.

ALTER TABLE utilisateur_sites RENAME TO utilisateur_sites_droits;
ALTER TABLE utilisateur_sites_droits ADD COLUMN accorde_le INTEGER;
ALTER TABLE utilisateur_sites_droits ADD COLUMN retire_le INTEGER;   -- NULL = current right

CREATE VIEW utilisateur_sites AS
	SELECT utilisateur_id, site_id FROM utilisateur_sites_droits WHERE retire_le IS NULL;

-- Inserting into the view grants the right, or gives it back if it had been removed.
CREATE TRIGGER utilisateur_sites_accorder INSTEAD OF INSERT ON utilisateur_sites
BEGIN
	INSERT INTO utilisateur_sites_droits (utilisateur_id, site_id, accorde_le)
		VALUES (NEW.utilisateur_id, NEW.site_id, unixepoch())
		ON CONFLICT (utilisateur_id, site_id) DO UPDATE SET retire_le = NULL, accorde_le = excluded.accorde_le
		WHERE retire_le IS NOT NULL;
END;
