-- Version 5: idx_observations_dedup gains the direction bucket (#2550), as
-- SQLite's dbschema.ensureObservationsDedupIndex rebuilds it. An explicit TX
-- report from an observer and its reception reports of the same transmission
-- and path are now separate observations; a repeat of either still merges.
-- The key is dbschema.ObservationDedupKeyPG, which the ingestor's UPSERT names
-- as its ON CONFLICT target, so the two must stay identical.
--
-- Every existing row is unique under the old three-part key, so it is unique
-- under the four-part one too: no duplicate pass is needed. The new index is
-- built under a temporary name first, so readers are only blocked by DROP
-- INDEX's exclusive lock for the short tail of this transaction rather than
-- for the whole build. The name stays idx_observations_dedup.
--
-- Never edit this file once shipped: add a new NNNN_name.sql instead.

CREATE UNIQUE INDEX idx_observations_dedup_v5 ON observations(transmission_id, observer_idx, COALESCE(path_json, ''), (direction IS NOT DISTINCT FROM 'tx'));
DROP INDEX idx_observations_dedup;
ALTER INDEX idx_observations_dedup_v5 RENAME TO idx_observations_dedup;
