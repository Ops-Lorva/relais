-- Opérations préparées (jalon 6, tâche 4). Migration additive.
-- transfert_id : la préparation du fichier de l'opération sur le boîtier
-- (servi jusqu'à jusqua, annulée avec l'opération) ; annulee_par :
-- l'utilisateur qui a annulé. Index du suivi par l'exécution liée.
ALTER TABLE operations ADD COLUMN transfert_id INTEGER REFERENCES transferts (id);
ALTER TABLE operations ADD COLUMN annulee_par INTEGER;
CREATE INDEX operations_execution ON operations (execution_id) WHERE execution_id IS NOT NULL;
