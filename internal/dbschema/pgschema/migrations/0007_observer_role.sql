-- Version 7: observers.role (#2733), the firmware role from the /status field
-- `role`, as sent. NULL means the observer never reported one. SQLite adds it
-- in dbschema.ensureObserverRoleColumn; the server probes for the column and
-- reports null until it exists.
--
-- Never edit this file once shipped: add a new NNNN_name.sql instead.

ALTER TABLE observers ADD COLUMN role TEXT COLLATE "C";
