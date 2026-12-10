-- Variant of a device: refines a type without touching its constraint
-- (a power strip is an "autre" of variant "multiprise"). Validated
-- by the code.
ALTER TABLE site_equipements ADD COLUMN variante TEXT NOT NULL DEFAULT '';
