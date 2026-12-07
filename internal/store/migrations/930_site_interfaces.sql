-- Les interfaces d'un équipement (Vlan100, Gi1/0/1, LAN…), chacune avec
-- son adresse : un tableau JSON [{"nom":"","adresse":""}]. Remplace
-- autres_adresses, dont le contenu est repris au démarrage du hub.
ALTER TABLE site_equipements ADD COLUMN interfaces TEXT NOT NULL DEFAULT '[]';
