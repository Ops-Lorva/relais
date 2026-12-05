-- Fichier déposé par le réseau (M2 de l'audit v1) : arrivé par TFTP sur
-- un boîtier, hors de toute action lancée depuis le hub (un équipement,
-- ou n'importe quel poste du réseau du client, l'a écrit). L'interface le
-- signale par une puce. Les fichiers déjà gardés ne sont pas marqués :
-- rien ne distingue après coup un dépôt TFTP d'un dépôt d'exécution.

ALTER TABLE fichiers ADD COLUMN depose_reseau INTEGER NOT NULL DEFAULT 0 CHECK (depose_reseau IN (0, 1));
