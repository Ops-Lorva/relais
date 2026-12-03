-- Langue de l'interface, choisie par chaque utilisateur. Les comptes
-- existants restent en français.

ALTER TABLE utilisateurs ADD COLUMN langue TEXT NOT NULL DEFAULT 'fr' CHECK (langue IN ('fr', 'en', 'es'));
