import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("sqlite_bench", HERE / "run.py")
bench = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bench)


class SQLiteControls(unittest.TestCase):
    def test_legacy_and_current_table_inventories_remain_complete(self):
        additions = ["tx_rewrite_feed", "key_backfill_state", "key_backfill_done", "client_node_names",
                     "observer_radios", "observation_radios", "observer_neighbor_reports", "catalog_keys"]
        for extra_count in (0, 3, 4, 7, 8):
            with self.subTest(extra_count=extra_count), tempfile.TemporaryDirectory() as directory:
                source = Path(directory) / "corpus.sqlite"
                names = bench.TABLES + additions[:extra_count]
                with bench.sqlite3.connect(source) as db:
                    for name in names:
                        db.execute(f'CREATE TABLE "{name}"(value TEXT)')
                        db.execute(f'INSERT INTO "{name}" VALUES(?)', ("synthetic",))
                db.close()
                tables = bench.table_manifest(source)
                self.assertEqual(len(tables), 18 + extra_count)
                self.assertEqual(set(bench.validate(source, tables)), set(names))

    def test_observer_identity_is_digested_once_and_relinking_is_detected(self):
        for declaration, identity in (("", "rowid"), ("rowid INTEGER PRIMARY KEY,", "rowid"),
                                      ("idx INTEGER PRIMARY KEY AUTOINCREMENT,", "idx")):
            with self.subTest(identity=declaration), tempfile.TemporaryDirectory() as directory:
                source = Path(directory) / "corpus.sqlite"
                with bench.sqlite3.connect(source) as db:
                    db.execute(f"CREATE TABLE observers({declaration}id TEXT UNIQUE)")
                    db.execute(f"INSERT INTO observers({identity},id) VALUES(42,'one'),(105,'two')")
                db.close()
                tables = bench.table_manifest(source, required=["observers"])
                self.assertEqual(tables, [{"name": "observers", "columns": [identity, "id"]}])
                before = bench.validate(source, tables)
                with bench.sqlite3.connect(source) as db:
                    db.execute(f"UPDATE observers SET {identity}=106 WHERE id='two'")
                db.close()
                self.assertNotEqual(bench.validate(source, tables), before)

    def test_catalog_receipts_shift_together_and_preserve_key_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / "corpus.sqlite"
            with bench.sqlite3.connect(source) as db:
                db.execute("CREATE TABLE catalog_keys(kind TEXT, name TEXT, key_hex TEXT, status TEXT, "
                           "hits INTEGER, threshold INTEGER, window_n INTEGER, candidates INTEGER, "
                           "first_seen INTEGER, updated_at INTEGER, PRIMARY KEY(kind,name)) WITHOUT ROWID")
                evidence = ("channel", "#bench-00", "01" * 16, "proposed", 4, 3, 100, 1)
                db.execute("INSERT INTO catalog_keys VALUES(?,?,?,?,?,?,?,?,?,?)", (*evidence, 100, 107))
            db.close()
            with mock.patch.object(bench, "TABLES", ["catalog_keys"]):
                tables = bench.table_manifest(source)
                before = bench.validate(source, tables)
                bench.freshen(source, 90)
                self.assertNotEqual(bench.validate(source, tables), before)
            with bench.sqlite3.connect(source) as db:
                row = db.execute("SELECT * FROM catalog_keys").fetchone()
            db.close()
            self.assertEqual(row, (*evidence, 190, 197))

    def test_neighbor_receipt_is_freshened_but_reported_device_time_is_preserved(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / "corpus.sqlite"
            with bench.sqlite3.connect(source) as db:
                db.execute("CREATE TABLE observer_neighbor_reports(received_at TEXT, reported_at TEXT)")
                db.execute("INSERT INTO observer_neighbor_reports VALUES('2026-01-01T01:00:00Z','2026-01-01T00:59:55Z')")
            db.close()
            with mock.patch.object(bench, "TABLES", ["observer_neighbor_reports"]):
                tables = bench.table_manifest(source)
                before = bench.validate(source, tables)
                bench.freshen(source, 90)
                self.assertNotEqual(bench.validate(source, tables), before)
            with bench.sqlite3.connect(source) as db:
                self.assertEqual(db.execute("SELECT * FROM observer_neighbor_reports").fetchone(),
                                 ("2026-01-01T01:01:30Z", "2026-01-01T00:59:55Z"))
            db.close()

    def test_client_name_receipts_shift_without_changing_reported_clock(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / "corpus.sqlite"
            with bench.sqlite3.connect(source) as db:
                db.executescript("CREATE TABLE client_node_names("
                                 "id INTEGER PRIMARY KEY AUTOINCREMENT, target TEXT NOT NULL,"
                                 "rx_pubkey TEXT NOT NULL, observed_at TEXT NOT NULL,"
                                 "ingested_at TEXT NOT NULL, name TEXT NOT NULL, lat REAL,"
                                 "lon REAL, pos_acc_m REAL, repeater_clock INTEGER,"
                                 "UNIQUE(target, rx_pubkey, observed_at));")
                db.execute("INSERT INTO client_node_names VALUES(?,?,?,?,?,?,?,?,?,?)",
                           (1, "synthetic-target", "synthetic-receiver", "2026-01-01T00:00:00.123Z",
                            "2026-01-01T00:00:01Z", "Synthetic node", None, None, None, 1767225590))
            db.close()
            with mock.patch.object(bench, "TABLES", ["client_node_names"]):
                tables = bench.table_manifest(source)
                before = bench.validate(source, tables)
                bench.freshen(source, 10)
                after = bench.validate(source, tables)
            self.assertEqual(tables, [{"name": "client_node_names", "columns": [
                "id", "target", "rx_pubkey", "observed_at", "ingested_at", "name",
                "lat", "lon", "pos_acc_m", "repeater_clock"]}])
            self.assertNotEqual(before, after)
            with bench.sqlite3.connect(source) as db:
                row = db.execute("SELECT * FROM client_node_names").fetchone()
            db.close()
            self.assertEqual(row, (1, "synthetic-target", "synthetic-receiver",
                                   "2026-01-01T00:00:10.123Z", "2026-01-01T00:00:11Z",
                                   "Synthetic node", None, None, None, 1767225590))

    def test_all_application_tables_are_freshened_and_digested(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / "corpus.sqlite"
            with bench.sqlite3.connect(source) as db:
                db.executescript("CREATE TABLE observers(id TEXT); INSERT INTO observers VALUES('synthetic');"
                                 "CREATE TABLE key_backfill_state(started_at INTEGER, cursor INTEGER);"
                                 "INSERT INTO key_backfill_state VALUES(100, 7);"
                                 "CREATE TABLE key_backfill_done(done_at INTEGER);"
                                 "INSERT INTO key_backfill_done VALUES(110);"
                                 "CREATE TABLE tx_rewrite_feed(id INTEGER PRIMARY KEY AUTOINCREMENT, created_at INTEGER);"
                                 "INSERT INTO tx_rewrite_feed(created_at) VALUES(100);")
            db.close()
            with mock.patch.object(bench, "TABLES", ["observers"]):
                tables = bench.table_manifest(source)
                self.assertEqual({table["name"] for table in tables},
                                 {"observers", "key_backfill_state", "key_backfill_done", "tx_rewrite_feed"})
                before = bench.validate(source, tables)
                bench.freshen(source, 10)
                after = bench.validate(source, tables)
            self.assertEqual(before["observers"], after["observers"])
            self.assertNotEqual(before["key_backfill_state"], after["key_backfill_state"])
            with bench.sqlite3.connect(source) as db:
                state = db.execute("SELECT started_at, cursor FROM key_backfill_state").fetchone()
                feed = db.execute("SELECT created_at FROM tx_rewrite_feed").fetchone()
                done = db.execute("SELECT done_at FROM key_backfill_done").fetchone()
            db.close()
            self.assertEqual(state, (110, 7))
            self.assertEqual(feed, (110,))
            self.assertEqual(done, (120,))

    def test_quoted_identifiers_are_freshened_and_digested(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / "corpus.sqlite"
            with bench.sqlite3.connect(source) as db:
                db.executescript('CREATE TABLE observers(id TEXT);'
                                 'CREATE TABLE "extra""table"("value""column" TEXT, started_at INTEGER);'
                                 'INSERT INTO "extra""table" VALUES(\'synthetic\',100);')
            db.close()
            with mock.patch.object(bench, "TABLES", ["observers"]):
                tables = bench.table_manifest(source)
                before = bench.validate(source, tables)
                self.assertIn('extra"table', before, "quoted application table was omitted from validation")
                bench.freshen(source, 10)
                after = bench.validate(source, tables)
            self.assertNotEqual(before['extra"table'], after['extra"table'])
            with bench.sqlite3.connect(source) as db:
                values = db.execute('SELECT "value""column", started_at FROM "extra""table"').fetchone()
            db.close()
            self.assertEqual(values, ("synthetic", 110))

    def test_validation_rejects_unaccounted_application_schema_changes(self):
        for statement in ("CREATE TABLE extra(value TEXT)", "ALTER TABLE observers ADD COLUMN extra TEXT",
                          "DROP TABLE observers"):
            with self.subTest(statement=statement), tempfile.TemporaryDirectory() as directory:
                source = Path(directory) / "corpus.sqlite"
                with bench.sqlite3.connect(source) as db:
                    db.execute("CREATE TABLE observers(id TEXT)")
                db.close()
                with mock.patch.object(bench, "TABLES", ["observers"]):
                    tables = bench.table_manifest(source)
                with bench.sqlite3.connect(source) as db:
                    db.execute(statement)
                db.close()
                try:
                    bench.validate(source, tables)
                except Exception as error:
                    self.assertIsInstance(error, RuntimeError)
                    self.assertRegex(str(error), "schema differs")
                else:
                    self.fail("validation accepted unaccounted application schema changes")

    def test_manifest_still_requires_the_canonical_application_tables(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / "corpus.sqlite"
            with bench.sqlite3.connect(source) as db:
                db.execute("CREATE TABLE unrelated(value TEXT)")
            db.close()
            with self.assertRaisesRegex(ValueError, "corpus lacks canonical table"):
                bench.table_manifest(source)

    def test_completed_pair_requires_unchanged_input_and_equal_cache_coverage(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            events = root / "events.jsonl"
            events.write_text("synthetic input\n")
            digest = bench.sha256(events)
            for variant in ("baseline", "candidate"):
                run = root / "pair-00" / variant
                run.mkdir(parents=True)
                for filename in ("startup.json", "startup-hot1.json"):
                    bench.write_json(run / filename, {"health": {"loadedTx": 10, "loadedObs": 30}})
            source = root / ".runtime/pair-00.sqlite"
            source.parent.mkdir()
            source.write_bytes(b"immutable corpus")
            bench.write_json(root / "pair-00/corpus-offset.json", {"sha256": bench.sha256(source)})
            bench.verify_completed_pair(root, 0, events, digest)
            changed = root / "pair-00/candidate/startup-hot1.json"
            bench.write_json(changed, {"health": {"loadedTx": 10, "loadedObs": 29}})
            with self.assertRaisesRegex(RuntimeError, "coverage differs"):
                bench.verify_completed_pair(root, 0, events, digest)
            bench.write_json(changed, {"health": {"loadedTx": 10, "loadedObs": 30}})
            events.write_text("changed input\n")
            with self.assertRaisesRegex(RuntimeError, "event stream changed"):
                bench.verify_completed_pair(root, 0, events, digest)

    def test_server_and_workers_force_the_http_profiler_off(self):
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory)
            _,env=bench.server_settings("baseline",root/"data.sqlite",root,{"ENABLE_PPROF":"true"})
            self.assertEqual(env["ENABLE_PPROF"],"false")
            with mock.patch.object(bench,"spawn") as spawn:
                bench.worker(root/"server.test",dict(control_dir=str(root)),"server",{"ENABLE_PPROF":"true"},root/"log")
            self.assertEqual(spawn.call_args.kwargs["env"]["ENABLE_PPROF"],"false")
            self.assertIn("-test.run=^TestCoreScopeBenchmarkServer$",spawn.call_args.args[0])

    def test_summary_keeps_queue_service_and_total_as_separate_distributions(self):
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);run=root/"pair-00/baseline";run.mkdir(parents=True)
            events=[dict(**{"class":"request"},measured=True,status=200,scheduled_ns=10,dispatched_ns=20,completed_ns=30),
                    dict(**{"class":"request"},measured=True,status=200,scheduled_ns=100,dispatched_ns=120,completed_ns=160)]
            (run/"requests.jsonl").write_text("".join(json.dumps(row)+"\n" for row in events))
            summary=bench.summarize(root)
            self.assertEqual({row.get("timing") for row in summary},{"queue","service","end_to_end"})
            medians={row["timing"]:row["p50_ns"] for row in summary}
            self.assertEqual(medians,{"queue":10,"service":10,"end_to_end":20})

    def test_harness_ref_is_verified_independently_and_dirty_content_fails(self):
        with tempfile.TemporaryDirectory() as directory:
            here = Path(directory)
            (here / "run.py").write_text("print('reviewed')\n")
            calls = []
            def git(args, **kwargs):
                calls.append(args)
                if args[1] == "rev-parse": return "4" * 40 + "\n"
                if args[1] == "ls-tree": return "scripts/sqlite-benchmark/run.py\n"
                return "print('reviewed')\n"
            with mock.patch.object(bench, "command", side_effect=git):
                digest = bench.verify_harness(here, "4" * 40, here)
                self.assertEqual(len(digest), 64)
                (here / "run.py").write_text("print('changed')\n")
                with self.assertRaisesRegex(ValueError, "content differs"):
                    bench.verify_harness(here, "4" * 40, here)
                (here / "extra.py").write_text("unexpected\n")
                with self.assertRaisesRegex(ValueError, "files differ"):
                    bench.verify_harness(here, "4" * 40, here)
            self.assertTrue(any("4" * 40 + ":scripts/sqlite-benchmark/run.py" in call for call in calls))

    def test_bounded_cache_targets_cannot_relax_s_or_b(self):
        for corpus in ("S", "B"):
            self.assertIsNone(bench.declared_coverage(corpus, None, None))
            with self.assertRaises(ValueError): bench.declared_coverage(corpus, 1, 1)
        for counts in ((None,None),(1,None),(0,1),(-1,1),(2_000_000,18_000_000)):
            with self.assertRaises(ValueError): bench.declared_coverage("L", *counts)
        self.assertEqual(bench.corpus("L")["observations"],18_000_000)
        self.assertEqual(bench.declared_coverage("L",100000,1600000),dict(transmissions=100000,observations=1600000))

    def test_capacity_guard_uses_actual_available_memory_and_disk(self):
        from types import SimpleNamespace
        with mock.patch.object(bench.shutil,"disk_usage",return_value=SimpleNamespace(free=129*1024**3)):
            with mock.patch.object(bench.Path,"read_text",return_value="MemAvailable: 9000000 kB\n"):
                self.assertGreater(bench.capacity_preflight("L",Path("."))["available_ram_bytes"],8*1024**3)
            with mock.patch.object(bench.Path,"read_text",return_value="MemAvailable: 1000000 kB\n"):
                with self.assertRaisesRegex(ValueError,"available RAM"):bench.capacity_preflight("L",Path("."))
        with mock.patch.object(bench.shutil,"disk_usage",return_value=SimpleNamespace(free=1024)):
            with self.assertRaisesRegex(ValueError,"available disk"):bench.capacity_preflight("B",Path("."))

    def test_diagnostic_is_separate_and_requires_a_common_budget(self):
        with self.assertRaises(ValueError):bench.validate_profile("diagnostic",1,None)
        with self.assertRaises(ValueError):bench.validate_profile("diagnostic",5,"owned")
        bench.validate_profile("diagnostic",1,"owned")

    def test_private_raw_profiles_are_not_published(self):
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);run=root/"pair-00/baseline"
            private=run/".profiles/server";private.mkdir(parents=True)
            (private/"cpu.pprof").write_bytes(b"private raw profile")
            public=run/"profiles";public.mkdir()
            (public/"server-cpu-top.txt").write_text("safe module.function\n")
            bench.public_bundle(root)
            self.assertFalse((root/"public/pair-00/baseline/.profiles").exists())
            self.assertEqual((root/"public/pair-00/baseline/profiles/server-cpu-top.txt").read_text(),"safe module.function\n")

    def test_two_native_variants_alternate(self):
        self.assertEqual(bench.pair_order(2), [(0, "baseline"), (0, "candidate"), (1, "candidate"), (1, "baseline")])

    def test_baseline_and_candidate_are_independent_exact_revisions(self):
        bench.check_revisions("2" * 40, "3" * 40)
        bench.check_revisions("2" * 40, "2" * 40)  # A/A controller qualification.
        for left, right in (("master", "3" * 40), ("2" * 40, "HEAD")):
            with self.assertRaises(ValueError):
                bench.check_revisions(left, right)

    def test_both_variants_build_the_native_adapter_with_trimmed_paths(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            binaries, logs = root / "bin", root / "logs"
            binaries.mkdir(); logs.mkdir()
            for variant in ("baseline", "candidate"):
                with mock.patch.object(bench, "production_hash", return_value="stable"), mock.patch.object(bench, "command") as command:
                    bench.build(root, variant, binaries, {}, logs)
                overlay = json.loads((binaries / (variant + "-overlay.json")).read_text())
                adapters = [p for p in overlay["Replace"].values() if p.endswith("_adapter_test.go")]
                self.assertEqual(adapters, [str(HERE / "overlays/sqlite_adapter_test.go")])
                builds = [call.args[0] for call in command.call_args_list if call.args[0][0] == "go"]
                self.assertEqual(len(builds), 3)
                for args in builds:
                    self.assertIn("-trimpath", args)
                self.assertFalse(any("migrate" in str(arg) for args in builds for arg in args))


if __name__ == "__main__":
    unittest.main()
