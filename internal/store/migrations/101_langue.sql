-- Interface language, chosen by each user. The existing
-- accounts stay in French.

ALTER TABLE utilisateurs ADD COLUMN langue TEXT NOT NULL DEFAULT 'fr' CHECK (langue IN ('fr', 'en', 'es'));
