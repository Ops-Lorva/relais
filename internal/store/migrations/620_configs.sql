-- Configurations (jalon 6, tâche 2). Migration additive. nom_hote : le
-- hostname lu dans le fichier au dépôt (rattachement d'un dépôt TFTP, et
-- liste « à classer » sans déchiffrer). Index de la recherche de la
-- version précédente d'un équipement, par type.
ALTER TABLE configs ADD COLUMN nom_hote TEXT;
CREATE INDEX configs_equipement_type ON configs (equipement_id, type, recue_le);
