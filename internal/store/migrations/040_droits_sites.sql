-- Droits par site sans suppression : un site décoché est retiré (horodaté),
-- la ligne reste. utilisateur_sites devient une vue des droits en cours,
-- pour que les lecteurs existants (auth) n'aient rien à changer.

ALTER TABLE utilisateur_sites RENAME TO utilisateur_sites_droits;
ALTER TABLE utilisateur_sites_droits ADD COLUMN accorde_le INTEGER;
ALTER TABLE utilisateur_sites_droits ADD COLUMN retire_le INTEGER;   -- NULL = droit en cours

CREATE VIEW utilisateur_sites AS
	SELECT utilisateur_id, site_id FROM utilisateur_sites_droits WHERE retire_le IS NULL;

-- Insérer dans la vue accorde le droit, ou le rend s'il avait été retiré.
CREATE TRIGGER utilisateur_sites_accorder INSTEAD OF INSERT ON utilisateur_sites
BEGIN
	INSERT INTO utilisateur_sites_droits (utilisateur_id, site_id, accorde_le)
		VALUES (NEW.utilisateur_id, NEW.site_id, unixepoch())
		ON CONFLICT (utilisateur_id, site_id) DO UPDATE SET retire_le = NULL, accorde_le = excluded.accorde_le
		WHERE retire_le IS NOT NULL;
END;
