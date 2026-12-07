-- Un équipement présent dans plusieurs réseaux (routeur, switch géré sur
-- deux VLAN) n'a qu'une fiche : ses adresses en plus de la première,
-- séparées par une espace.
ALTER TABLE site_equipements ADD COLUMN autres_adresses TEXT NOT NULL DEFAULT '';
