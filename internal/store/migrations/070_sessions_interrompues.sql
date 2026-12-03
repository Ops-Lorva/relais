-- Sessions de terminal restées ouvertes par un hub arrêté net : au
-- démarrage, fin reçoit une heure estimée et interrompue passe à 1.
-- L'enregistrement est alors tronqué ; il reste lisible jusqu'au dernier
-- bloc complet.

ALTER TABLE sessions_terminal ADD COLUMN interrompue INTEGER NOT NULL DEFAULT 0;
