"""python -m unittest discover -s scripts/api-bench -p 'test_*.py'"""
import json
import os
import sqlite3
import sys
import tempfile
import threading
import unittest
from contextlib import closing
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import dataset
import run
import stats

SMALL = dict(seed=7, epoch=1_800_000_000, packets=400, observations=1600, nodes=120, observers=8, days=3)


class Dataset(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        cls.path = str(Path(cls.tmp.name) / "a.db")
        cls.facts = dataset.generate(cls.path, **SMALL)

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def rows(self, sql, path=None):
        with closing(sqlite3.connect(path or self.path)) as db:
            return db.execute(sql).fetchall()

    def dump(self, path):
        return [self.rows("SELECT * FROM %s ORDER BY 1, 2" % t, path)
                for t in ("nodes", "observers", "transmissions", "observations", "neighbor_edges")]

    def test_same_seed_same_database_other_seed_not(self):
        same, other = (str(Path(self.tmp.name) / n) for n in ("b.db", "c.db"))
        self.assertEqual(dataset.generate(same, **SMALL), self.facts)
        self.assertEqual(self.dump(same), self.dump(self.path))
        dataset.generate(other, **{**SMALL, "seed": 8})
        self.assertNotEqual(self.dump(other), self.dump(self.path))

    def test_requested_sizes(self):
        for table, want in (("transmissions", 400), ("observations", 1600), ("nodes", 120), ("observers", 8)):
            self.assertEqual(self.rows("SELECT COUNT(*) FROM " + table), [(want,)])

    def test_every_packet_is_heard_at_most_once_per_observer(self):
        self.assertEqual(self.rows("SELECT COUNT(DISTINCT transmission_id) FROM observations"), [(400,)])
        self.assertEqual(self.rows("SELECT 1 FROM observations GROUP BY transmission_id, observer_idx "
                                   "HAVING COUNT(*) > 1"), [])

    def test_timestamps_stay_in_the_window(self):
        lo, hi = self.rows("SELECT MIN(timestamp), MAX(timestamp) FROM observations")[0]
        self.assertGreaterEqual(lo, SMALL["epoch"] - 3 * 86400)
        self.assertLessEqual(hi, SMALL["epoch"])

    def test_raw_packet_matches_the_decoded_columns(self):
        seen = set()
        for raw, ptype, route, decoded, path in self.rows(
                "SELECT raw_hex, payload_type, route_type, decoded_json, "
                "(SELECT path_json FROM observations o WHERE o.transmission_id = t.id ORDER BY o.id LIMIT 1) "
                "FROM transmissions t"):
            b = bytes.fromhex(raw)
            self.assertEqual((b[0] >> 2 & 15, b[0] & 3), (ptype, route))
            size, hops = (b[1] >> 6) + 1, b[1] & 63
            self.assertEqual([b[2 + i * size:2 + (i + 1) * size].hex().upper() for i in range(hops)],
                             json.loads(path))
            if ptype == dataset.ADVERT:
                d, body = json.loads(decoded), b[2 + size * hops:]
                self.assertEqual(body[:32].hex(), d["pubKey"])
                self.assertEqual(body[100], d["flags"]["raw"])
                self.assertEqual(body[109:].decode(), d["name"])
            seen.add(ptype)
        self.assertEqual(seen, set(dataset.TYPE_WEIGHTS))

    def test_path_hops_are_linked_repeaters(self):
        rng = dataset.random.Random(3)
        mesh = dataset.Mesh(rng, 200, 5)
        for origin in range(200):
            hops = mesh.path(rng, origin, 2)
            self.assertNotIn(mesh.observers[2], hops)
            for a, b in zip(hops, hops[1:]):
                self.assertIn(b, mesh.links[a])
            if hops:
                self.assertIn(mesh.observers[2], mesh.links[hops[-1]])

    def test_resolved_path_names_only_certain_hops(self):
        """The ingestor's rule: cmd/ingestor/path_resolver.go and marshalResolvedPath."""
        relays = [pk for pk, in self.rows("SELECT public_key FROM nodes WHERE role IN ('repeater', 'room')")]
        named = empty = 0
        for path, resolved in self.rows("SELECT path_json, resolved_path FROM observations"):
            want = []
            for hop in json.loads(path):
                match = [pk for pk in relays if pk.startswith(hop.lower())]
                want.append(match[0] if len(hop) >= 4 and len(match) == 1 else None)
            if any(want):
                named += 1
                self.assertEqual(json.loads(resolved), want)
            else:
                empty += 1
                self.assertIsNone(resolved)
        self.assertGreater(named, 0)
        self.assertGreater(empty, 0)

    def test_a_hop_that_fits_two_relays_is_not_named(self):
        roles = {"aaaa01": "repeater", "aaaa02": "repeater", "bbbb01": "repeater", "bbbb02": "room",
                 "cccc01": "repeater", "cccc02": "companion"}
        mesh = SimpleNamespace(nodes=[{"pk": pk, "role": role} for pk, role in roles.items()])
        resolve = dataset.certain_hops(mesh)
        self.assertEqual(json.loads(resolve([0, 2, 4], 2)), [None, None, "cccc01"])
        self.assertEqual(json.loads(resolve([0, 2, 4], 3)), ["aaaa01", "bbbb01", "cccc01"])
        self.assertIsNone(resolve([0, 2], 2))
        self.assertIsNone(resolve([4], 1))

    def test_impossible_sizes_are_refused(self):
        for bad in ({"observations": 399}, {"observations": 3201}, {"nodes": 7}):
            with self.assertRaises(ValueError):
                dataset.generate(":memory:", **{**SMALL, **bad})


class Verdict(unittest.TestCase):
    def test_clear_changes(self):
        self.assertEqual(stats.verdict([10, 11, 12], [20, 21, 22]), stats.SLOWER)
        self.assertEqual(stats.verdict([20, 21, 22], [10, 11, 12]), stats.FASTER)

    def test_one_overlapping_round_is_noise(self):
        self.assertEqual(stats.verdict([10, 11, 30], [20, 21, 22]), stats.NOISE)

    def test_small_changes_do_not_count(self):
        self.assertEqual(stats.verdict([100, 101, 102], [108, 109, 110]), stats.SAME)  # under 10%
        self.assertEqual(stats.verdict([0.2, 0.2, 0.2], [0.9, 0.9, 0.9]), stats.SAME)  # under 1 ms

    def test_a_failed_round_fails_the_metric(self):
        self.assertEqual(stats.verdict([10, 11], [5, None]), stats.FAILED)

    def test_quantile_is_nearest_rank(self):
        self.assertEqual(stats.quantile(range(1, 21), 0.95), 19)
        self.assertEqual(stats.quantile([5], 0.5), 5)


def fake_side(ref, ms, error=None, retries=0, size=1000):
    entry = {"cold": ms * 2, "warm": [ms] * 4, "bytes": size, "retries": retries, "error": error}
    return {"ref": ref, "commit": ref, "rounds": [
        {"startup_ms": 1000.0, "peak_mib": None, "settled": True, "endpoints": {"nodes": entry}}] * 5}


class Report(unittest.TestCase):
    def render(self, base, head, rounds=5):
        result = {"base": base, "head": head, "date": "today",
                  "params": {**SMALL, "rounds": rounds, "warm": 4},
                  "environment": {"platform": "p", "cpu": "c", "cpus": 1, "go": "g", "python": "3"}}
        result["comparison"] = stats.compare(base, head)
        return stats.report(result)

    def test_regression_is_reported(self):
        text = self.render(fake_side("a", 10.0), fake_side("b", 20.0))
        self.assertIn("**3 slower, 0 faster, 0 failed**", text)
        self.assertIn("| nodes | 10.0 | 20.0 | +100% | slower |", text)
        self.assertNotIn("Peak memory", text)  # not measured
        self.assertNotIn("not reliable", text)

    def test_fast_error_is_a_failure(self):
        text = self.render(fake_side("a", 10.0), fake_side("b", 0.1, "HTTP 500"))
        self.assertIn("0 faster, 3 failed", text)
        self.assertIn("- head, nodes: HTTP 500", text)

    def test_quicker_with_less_data_is_not_faster(self):
        text = self.render(fake_side("a", 20.0), fake_side("b", 10.0, size=500))
        self.assertIn("**0 slower, 0 faster, 0 failed**, 3 quicker with a smaller answer", text)
        self.assertIn("| nodes | 1.0 | 0.5 | -50% |", text)
        self.assertIn("3 faster", self.render(fake_side("a", 20.0), fake_side("b", 10.0, size=960)))

    def test_slower_stays_slower_whatever_the_size(self):
        self.assertIn("**3 slower", self.render(fake_side("a", 10.0), fake_side("b", 20.0, size=500)))

    def test_exit_status(self):
        def status(*verdicts):
            return stats.exit_status([{"verdict": v} for v in verdicts])
        self.assertEqual(status(stats.SAME, stats.NOISE, stats.FASTER, stats.SMALLER), 0)
        self.assertEqual(status(stats.SAME, stats.SLOWER), 1)
        self.assertEqual(status(stats.SLOWER, stats.FAILED), 2)

    def test_caveats_are_shown(self):
        text = self.render(fake_side("a", 10.0), fake_side("b", 10.0, retries=2), rounds=2)
        self.assertIn("**0 slower, 0 faster, 0 failed**", text)
        self.assertIn("not reliable", text)
        self.assertIn("## Not ready at the first request", text)


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    answers = []

    def do_GET(self):
        status, headers, body = self.answers.pop(0) if len(self.answers) > 1 else self.answers[0]
        self.send_response(status)
        for k, v in {**headers, "Content-Length": str(len(body))}.items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class StoreReadiness(unittest.TestCase):
    def wait(self, *snapshots):
        # Exercise both requests and the real wait loop without starting a server.
        responses = []
        for store in snapshots:
            responses.extend([(200, b"{}", 0, None),
                              (200, json.dumps({"packetStore": store}).encode(), 0, None)])
        with patch.object(run.Client, "get", side_effect=responses) as get, \
                patch.object(run.time, "sleep"):
            elapsed = run.wait_ready(SimpleNamespace(poll=lambda: None), 0, SMALL, run.time.monotonic())
            self.assertEqual(get.call_count, len(responses))
            return elapsed

    def test_checks_counts_only_after_background_fill(self):
        loading = dict(inMemory=400, totalObservations=800, backgroundLoadComplete=False)
        loaded = dict(inMemory=400, totalObservations=1600, backgroundLoadComplete=True)
        self.assertGreaterEqual(self.wait(loading, loaded), 0)

    def test_matching_packets_do_not_hide_wrong_observation_count(self):
        for n in (0, 1599, 1601):
            with self.subTest(observations=n), self.assertRaisesRegex(RuntimeError, "%d of 1600 observations" % n):
                self.wait(dict(inMemory=400, totalObservations=n))

    def test_missing_observation_count_cannot_qualify_a_run(self):
        with self.assertRaisesRegex(RuntimeError, "totalObservations"):
            self.wait(dict(inMemory=400))

    def test_observation_count_must_be_an_integer(self):
        for value in (None, True, "1600", 1600.0, 1599.5):
            with self.subTest(value=value), self.assertRaisesRegex(RuntimeError, "totalObservations"):
                self.wait(dict(inMemory=400, totalObservations=value))

    def test_packet_and_load_failure_checks_still_apply(self):
        with self.assertRaisesRegex(RuntimeError, "399 of 400 packets"):
            self.wait(dict(inMemory=399, totalObservations=1600))
        with self.assertRaisesRegex(RuntimeError, "failed to load"):
            self.wait(dict(inMemory=400, totalObservations=1600, backgroundLoadFailed=True))


class Measure(unittest.TestCase):
    def measure(self, *answers):
        Handler.answers = list(answers)
        server = HTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        client = run.Client(server.server_port)
        try:
            return run.measure(client, "/x", "nodes", warm=3)
        finally:
            client.conn.close()
            server.shutdown()
            server.server_close()

    def test_good_answer(self):
        r = self.measure((200, {}, b'{"nodes":[1]}'))
        self.assertIsNone(r["error"])
        self.assertEqual((len(r["warm"]), r["retries"]), (3, 0))

    def test_still_computing_is_waited_out(self):
        r = self.measure((202, {"Retry-After": "0.01"}, b"{}"), (503, {"Retry-After": "0.01"}, b"{}"),
                         (200, {}, b'{"nodes":[1]}'))
        self.assertIsNone(r["error"])
        self.assertEqual(r["retries"], 2)
        self.assertGreaterEqual(r["cold"], 2 * run.POLL * 1000 * 0.9)  # the wait counts
        self.assertEqual(r["bytes"], len(b'{"nodes":[1]}'))

    def test_empty_and_failing_answers_are_errors(self):
        self.assertEqual(self.measure((200, {}, b'{"nodes":[]}'))["error"], "empty answer (nodes)")
        self.assertEqual(self.measure((500, {}, b"{}"))["error"], "HTTP 500")
        self.assertEqual(self.measure((503, {}, b"{}"))["error"], "HTTP 503")

    def test_error_during_warm_requests(self):
        r = self.measure((200, {}, b'{"nodes":[1]}'), (500, {}, b"{}"))
        self.assertEqual(r["error"], "HTTP 500")


class ProcessUsage(unittest.TestCase):
    @unittest.skipUnless(sys.platform in ("linux", "win32"), "not measured on this platform")
    def test_own_process(self):
        cpu, peak = run.process_usage(os.getpid())
        self.assertGreater(cpu, 0)
        self.assertGreater(peak, 2 ** 20)
        self.assertLess(peak, 2 ** 40)


if __name__ == "__main__":
    unittest.main()
