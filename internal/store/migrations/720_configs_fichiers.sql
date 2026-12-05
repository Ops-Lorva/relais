-- Refonte 0.7 : une configuration sauvegardée devient un fichier du
-- dossier « Configurations » de son site (bibliothèque, dossier sensible).
-- L'historique des versions n'est plus servi : la table est archivée sous
-- un autre nom, sans perdre une ligne ; les fichiers chiffrés
-- configs/<id>.rlv restent en place.
ALTER TABLE configs RENAME TO archive_configs;

-- Correspondance d'une ancienne configuration et du fichier qui la
-- remplace, posée par la conversion (configs.Convertir, au démarrage,
-- reprise sans doublon après une coupure) ; sert aussi aux redirections
-- des anciennes adresses /configs/{id}.
CREATE TABLE configs_fichiers (
	config_id   INTEGER PRIMARY KEY REFERENCES archive_configs (id),
	fichier_id  INTEGER REFERENCES fichiers (id),
	converti_le INTEGER NOT NULL
);
