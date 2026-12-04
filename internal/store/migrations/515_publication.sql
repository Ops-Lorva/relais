-- Jalon 5, tâche 6 : publication des scripts.
-- Empreinte et taille de l'objet signé (archive du script), pour décrire
-- une version signée sans relire ni déchiffrer son archive.
ALTER TABLE signatures ADD COLUMN sha256 TEXT;
ALTER TABLE signatures ADD COLUMN taille INTEGER;
-- Scripts refusés par le boîtier pour la dernière liste acquittée
-- (ScriptsOK.Refuses, « slug@version », en JSON).
ALTER TABLE boitiers ADD COLUMN scripts_refuses TEXT;
