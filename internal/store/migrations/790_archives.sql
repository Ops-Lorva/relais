-- Refonte 0.7 : Relais ne tient plus d'inventaire du matériel du client.
-- Les tables de l'inventaire (jalons 5 et 6) sont archivées sous un autre
-- nom, sans perdre une ligne ; plus aucun code n'y lit ni n'y écrit, sauf
-- les redirections des anciennes adresses /equipment… (internal/anciennes),
-- qui lisent archive_equipements. Les clés étrangères qui les visent
-- (operations.equipement_id, archive_configs.equipement_id, et celles des
-- tables archivées entre elles) suivent le renommage. Aucune suppression.
ALTER TABLE equipement_connexions RENAME TO archive_equipement_connexions;
ALTER TABLE candidats RENAME TO archive_candidats;
ALTER TABLE equipement_interfaces RENAME TO archive_equipement_interfaces;
ALTER TABLE equipement_vlans RENAME TO archive_equipement_vlans;
ALTER TABLE equipement_voisins RENAME TO archive_equipement_voisins;
ALTER TABLE stockages RENAME TO archive_stockages;
ALTER TABLE equipement_fichiers RENAME TO archive_equipement_fichiers;
ALTER TABLE equipement_executions RENAME TO archive_equipement_executions;
ALTER TABLE equipements RENAME TO archive_equipements;
