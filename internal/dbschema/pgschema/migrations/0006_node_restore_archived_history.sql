-- Version 6: the one-time repair SQLite runs as node_restore_archived_history_v1
-- (cmd/ingestor/db.go, #2647). Until then a node that came back from
-- inactive_nodes was re-inserted with the first_seen of its return and an
-- advert_count of 0. A node whose archived row ends before its current first
-- seen is that returned node: it gets the archived first_seen back and the
-- archived adverts added to its count. The node upsert keeps both from now on.
-- Recording the SQLite name keeps _migrations the same on both backends.
--
-- Never edit this file once shipped: add a new NNNN_name.sql instead.

UPDATE nodes SET
	first_seen = (SELECT i.first_seen FROM inactive_nodes i WHERE i.public_key = nodes.public_key),
	advert_count = COALESCE(advert_count, 0) +
		COALESCE((SELECT i.advert_count FROM inactive_nodes i WHERE i.public_key = nodes.public_key), 0)
WHERE EXISTS (
	SELECT 1 FROM inactive_nodes i WHERE i.public_key = nodes.public_key
		AND i.first_seen < nodes.first_seen AND i.last_seen <= nodes.first_seen
);

INSERT INTO _migrations (name) VALUES ('node_restore_archived_history_v1') ON CONFLICT DO NOTHING;
