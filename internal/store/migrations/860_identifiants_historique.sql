-- Anciennes valeurs d'un identifiant : chaque valeur remplacée ou effacée
-- y est gardée scellée (chiffrement.Trousseau), avec la date et l'auteur
-- du changement. Rien n'en est jamais retiré.
CREATE TABLE identifiants_historique (
	id               INTEGER PRIMARY KEY,
	identifiant_id   INTEGER NOT NULL REFERENCES identifiants (id),
	champ            TEXT NOT NULL CHECK (champ IN ('utilisateur', 'mdp', 'enable', 'cle_ssh', 'snmp')),
	valeur           BLOB NOT NULL,
	remplace_le      INTEGER NOT NULL,
	remplace_par     INTEGER REFERENCES utilisateurs (id),
	remplace_par_nom TEXT NOT NULL
);
CREATE INDEX identifiants_historique_identifiant ON identifiants_historique (identifiant_id, remplace_le);
