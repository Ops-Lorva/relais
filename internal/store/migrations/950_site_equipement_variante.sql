-- Variante d'un équipement : précise un type sans toucher à sa contrainte
-- (une multiprise est un « autre » de variante « multiprise »). Validée
-- par le code.
ALTER TABLE site_equipements ADD COLUMN variante TEXT NOT NULL DEFAULT '';
