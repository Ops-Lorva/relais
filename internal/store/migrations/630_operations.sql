-- Prepared operations (milestone 6, task 4). Additive migration.
-- transfert_id: the preparation of the operation's file on the box
-- (served until jusqua, cancelled with the operation); annulee_par:
-- the user who cancelled. Index for tracking by the linked execution.
ALTER TABLE operations ADD COLUMN transfert_id INTEGER REFERENCES transferts (id);
ALTER TABLE operations ADD COLUMN annulee_par INTEGER;
CREATE INDEX operations_execution ON operations (execution_id) WHERE execution_id IS NOT NULL;
