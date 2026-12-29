"""Tests for compact-db.py, run by test-all.sh through tests/unit/test-compact-db.js."""
import contextlib
import importlib.util
import io
import os
import sqlite3
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("compact_db", os.path.join(os.path.dirname(__file__), "compact-db.py"))
compact_db = importlib.util.module_from_spec(spec)
spec.loader.exec_module(compact_db)

PACKET = "1501AADEADBEEF"


class FrameTest(unittest.TestCase):
    def test_same_split_as_packetpath(self):
        # The cases of TestHeaderPrefixAndReconstruct (internal/packetpath/path_test.go).
        payload = "DEADBEEF"
        for frame, prefix in (
                ("1500" + payload, "1500"), ("1502AABB" + payload, "1502AABB"), ("1581aabbcc" + payload, "1581aabbcc"),
                ("1641AABB" + payload, "1641AABB"), ("140102030401AA" + payload, "140102030401AA"),
                ("170102030400" + payload, "170102030400"), ("2603101112" + payload, "2603101112"),
                ("1560" + "ABCD" * 32 + payload, "1560" + "ABCD" * 32), ("15C1AABBCCDD" + payload, ""),
                ("1505AABB", ""), ("15", ""), ("zz02AABB" + payload, ""), ("", ""), (None, "")):
            self.assertEqual(compact_db.header_prefix_len(frame), len(prefix), frame)

    def test_only_what_can_be_restored(self):
        self.assertEqual(compact_db.compact_frame("1502AABBDEADBEEF", PACKET), "+1502AABB")
        self.assertEqual(compact_db.compact_frame("+1502AABB", PACKET), "+1502AABB")
        # Truncated header-only frames have no payload to drop and must stay unmarked.
        self.assertEqual(compact_db.compact_frame("1502AABB", PACKET), "1502AABB")
        self.assertEqual(compact_db.compact_frame("1240", "1240ab"), "1240")
        for raw, packet in (("1502AABBDEADBE", PACKET), ("1502AABBDEADBEEF", ""), ("1502AABBDEADBEEF", None), (None, PACKET), ("", PACKET)):
            self.assertEqual(compact_db.compact_frame(raw, packet), raw)


class ConvertTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.path = os.path.join(self.dir.name, "mesh core.db")
        db = sqlite3.connect(self.path)
        db.executescript("""
            PRAGMA journal_mode = WAL;
            CREATE TABLE transmissions (id INTEGER PRIMARY KEY, raw_hex TEXT);
            CREATE TABLE observations (id INTEGER PRIMARY KEY, transmission_id INTEGER, path_json TEXT, raw_hex TEXT, resolved_path TEXT);
            CREATE TABLE _async_migrations (name TEXT, status TEXT);
            INSERT INTO _async_migrations VALUES ('advert_route_evidence_v1', 'done');
            INSERT INTO transmissions VALUES (1, '%s');
            INSERT INTO observations VALUES (1, 1, '["AA"]', '1501AADEADBEEF', '["aa11"]'), (2, 1, '["AA","BB"]', '1502AABBDEADBEEF', NULL),
                (3, 1, '[]', NULL, NULL), (4, 1, '[]', '1500', NULL), (900, 1, '["CC"]', '1501CCFFFF', '["cc11"]');""" % PACKET)
        db.close()

    def tearDown(self):
        self.dir.cleanup()

    def run_tool(self, *args):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            compact_db.main([self.path, *args])
        return out.getvalue()

    def rows(self):
        db = sqlite3.connect(self.path)
        try:
            return db.execute("SELECT id, raw_hex, resolved_path FROM observations ORDER BY id").fetchall()
        finally:
            db.close()

    def test_converts_and_repeats(self):
        want = [(1, "+1501AA", None), (2, "+1502AABB", None), (3, None, None), (4, "1500", None), (900, "1501CCFFFF", None)]
        self.assertIn("3 rows converted", self.run_tool("--batch", "2"))
        self.assertEqual(self.rows(), want)
        self.assertIn("0 rows converted", self.run_tool("--no-vacuum"))
        self.assertEqual(self.rows(), want)

    def test_dry_run_changes_nothing(self):
        before = self.rows()
        self.assertIn("would become", self.run_tool("--dry-run"))
        self.assertEqual(self.rows(), before)

    def test_refuses_a_database_in_use(self):
        other = sqlite3.connect(self.path)
        other.execute("SELECT * FROM observations").fetchall()  # an idle reader, like a stopped-looking server
        try:
            with self.assertRaisesRegex(SystemExit, "in use"):
                self.run_tool()
        finally:
            other.close()

    def test_refuses_unfinished_migrations(self):
        before = self.rows()
        for change in ("UPDATE _async_migrations SET status = 'pending_async'", "DELETE FROM _async_migrations", "DROP TABLE _async_migrations"):
            db = sqlite3.connect(self.path)
            db.execute(change)
            db.commit()
            db.close()
            with self.assertRaisesRegex(SystemExit, "migrations not finished: advert_route_evidence_v1"):
                self.run_tool()
            self.assertEqual(self.rows(), before)

    def test_refuses_a_missing_file(self):
        with self.assertRaisesRegex(SystemExit, "no database"):
            compact_db.main([self.path + ".nope"])
        self.assertFalse(os.path.exists(self.path + ".nope"))


if __name__ == "__main__":
    unittest.main()
