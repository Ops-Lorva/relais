-- 0.7 redesign: Relais no longer keeps an inventory of the customer's hardware.
-- The inventory tables (milestones 5 and 6) are archived under another
-- name, without losing a row; no code reads or writes them any more, except
-- the redirects of the old /equipment… addresses (internal/anciennes),
-- which read archive_equipements. The foreign keys that target them
-- (operations.equipement_id, archive_configs.equipement_id, and those of the
-- archived tables among themselves) follow the renaming. No deletion.
ALTER TABLE equipement_connexions RENAME TO archive_equipement_connexions;
ALTER TABLE candidats RENAME TO archive_candidats;
ALTER TABLE equipement_interfaces RENAME TO archive_equipement_interfaces;
ALTER TABLE equipement_vlans RENAME TO archive_equipement_vlans;
ALTER TABLE equipement_voisins RENAME TO archive_equipement_voisins;
ALTER TABLE stockages RENAME TO archive_stockages;
ALTER TABLE equipement_fichiers RENAME TO archive_equipement_fichiers;
ALTER TABLE equipement_executions RENAME TO archive_equipement_executions;
ALTER TABLE equipements RENAME TO archive_equipements;
