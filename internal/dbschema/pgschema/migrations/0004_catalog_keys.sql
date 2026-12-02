-- Version 4: catalog_keys, the catalogue key tier (#2107), as SQLite's
-- dbschema.ensureCatalogKeys creates it. One row per catalogue name the
-- ingestor found evidence for; only 'promoted' rows are loaded into the key
-- sets, and 'rejected' is set by an operator (docs/catalogue-keys.md). The
-- ingestor writes it, the server never reads it; the reader role gets SELECT
-- through the writer's default privileges like every other table.
--
-- SQLite declares the table WITHOUT ROWID; here it is an ordinary table on the
-- same primary key.
--
-- Never edit this file once shipped: add a new NNNN_name.sql instead.

CREATE TABLE catalog_keys (
	kind       TEXT COLLATE "C" NOT NULL CHECK (kind IN ('channel', 'region')),
	name       TEXT COLLATE "C" NOT NULL,
	key_hex    TEXT COLLATE "C" NOT NULL,
	status     TEXT COLLATE "C" NOT NULL CHECK (status IN ('proposed', 'promoted', 'rejected')),
	hits       BIGINT NOT NULL DEFAULT 0,
	threshold  BIGINT NOT NULL DEFAULT 0,
	window_n   BIGINT NOT NULL DEFAULT 0,
	candidates BIGINT NOT NULL DEFAULT 0,
	first_seen BIGINT NOT NULL DEFAULT (extract(epoch from now()))::bigint,
	updated_at BIGINT NOT NULL DEFAULT (extract(epoch from now()))::bigint,
	PRIMARY KEY (kind, name)
);
