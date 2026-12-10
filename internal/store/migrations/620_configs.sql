-- Configurations (milestone 6, task 2). Additive migration. nom_hote: the
-- hostname read in the file at drop (attaching a TFTP drop, and
-- "à classer" list without decrypting). Index for searching the
-- previous version of a device, by type.
ALTER TABLE configs ADD COLUMN nom_hote TEXT;
CREATE INDEX configs_equipement_type ON configs (equipement_id, type, recue_le);
