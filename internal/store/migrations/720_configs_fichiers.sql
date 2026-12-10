-- 0.7 redesign: a saved configuration becomes a file of the
-- "Configurations" folder of its site (library, sensitive folder).
-- The version history is no longer served: the table is archived under
-- another name, without losing a row; the encrypted files
-- configs/<id>.rlv stay in place.
ALTER TABLE configs RENAME TO archive_configs;

-- Mapping of an old configuration and the file that
-- replaces it, set by the conversion (configs.Convertir, at startup,
-- resumed without duplicates after a cut); also serves the redirects
-- of the old /configs/{id} addresses.
CREATE TABLE configs_fichiers (
	config_id   INTEGER PRIMARY KEY REFERENCES archive_configs (id),
	fichier_id  INTEGER REFERENCES fichiers (id),
	converti_le INTEGER NOT NULL
);
