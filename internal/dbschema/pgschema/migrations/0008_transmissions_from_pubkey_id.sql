-- Version 8: idx_transmissions_from_pubkey gains id as its second key column.
--
-- A node's newest packets are read with
--   WHERE from_pubkey = ? ORDER BY id DESC LIMIT ?
-- (the server's GetRecentTransmissionsForNode, on every node detail request).
-- A SQLite index entry ends in the rowid, so SQLite's index on from_pubkey
-- returns one node's rows in id order as it is. A Postgres index on
-- from_pubkey alone does not, which left the planner two ways to answer. It
-- read every packet the node ever sent through the index, looked up the
-- observations of each and sorted: the generic plan, and the plan for any node
-- the statistics do not single out. Or it walked the primary key backward
-- until LIMIT rows of the node had turned up: the plan for a node the
-- statistics know, and a scan of much of the table once that node has gone
-- quiet. With id in the key the answer is one index range that stops after
-- LIMIT rows.
--
-- The index keeps its name and still serves every from_pubkey lookup; SQLite
-- needs no change. It is not unique and not partial, as before.
--
-- The new index is built under a temporary name first, so readers are only
-- blocked by DROP INDEX's exclusive lock for the short tail of this
-- transaction rather than for the whole build. The build itself blocks writes
-- to transmissions, which only the ingestor running this migration makes.
--
-- IF EXISTS: an operator who built (from_pubkey, id) by hand under another
-- name may have dropped the single-column index already; that must not stop
-- the upgrade. The hand-made index is left alone (docs/postgresql.md,
-- Upgrading, says to drop it).
--
-- Never edit this file once shipped: add a new NNNN_name.sql instead.

CREATE INDEX idx_transmissions_from_pubkey_v8 ON transmissions(from_pubkey, id);
DROP INDEX IF EXISTS idx_transmissions_from_pubkey;
ALTER INDEX idx_transmissions_from_pubkey_v8 RENAME TO idx_transmissions_from_pubkey;
