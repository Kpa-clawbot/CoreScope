#!/usr/bin/env python3
"""Compare the API latency of two CoreScope versions. See README.md."""
import argparse
import http.client
import io
import json
import os
import platform
import re
import shutil
import socket
import subprocess
import sys
import tarfile
import time
from pathlib import Path
from urllib.parse import quote

import dataset
import stats

ROOT = Path(__file__).resolve().parents[2]
WORK = Path.home() / ".cache" / "corescope-api-bench"
EXE = ".exe" if os.name == "nt" else ""
# Same tags as GO_BUILD_TAGS in the Makefile.
GO_TAGS = "netgo,osusergo,sqlite_omit_load_extension"
START_TIMEOUT = 600
REQUEST_TIMEOUT = 120
POLL = 0.25


def endpoints(facts):
    """(name, path, field that must not be empty; None = the body itself)."""
    node = "/api/nodes/" + facts["busiest_repeater"]
    channel = "/api/channels/" + quote(facts["channel"], safe="")
    return [
        ("packets", "/api/packets?limit=50", "packets"),
        ("packets grouped", "/api/packets?groupByHash=true&limit=50", "packets"),
        ("packets of a node", "/api/packets?limit=50&node=" + facts["busiest_repeater"], "packets"),
        ("packet detail", "/api/packets/" + facts["packet_hash"], "packet"),
        ("nodes", "/api/nodes?limit=500", "nodes"),
        ("node detail", node, "node"),
        ("node health", node + "/health", "stats"),
        ("node analytics 7d", node + "/analytics?days=7", "activityTimeline"),
        ("node paths", node + "/paths", "paths"),
        ("node reach 7d", node + "/reach?days=7", "links"),
        ("node neighbors", node + "/neighbors", "neighbors"),
        ("bulk health", "/api/nodes/bulk-health?limit=50", None),
        ("observers", "/api/observers", "observers"),
        ("channels", "/api/channels", "channels"),
        ("channel messages", channel + "/messages?limit=100", "messages"),
        ("analytics rf", "/api/analytics/rf", "packetsPerHour"),
        ("analytics rf 24h", "/api/analytics/rf?window=24h", "packetsPerHour"),
        ("analytics topology", "/api/analytics/topology", "topRepeaters"),
        ("analytics topology 24h", "/api/analytics/topology?window=24h", "topRepeaters"),
        ("analytics channels", "/api/analytics/channels", "channels"),
        ("analytics channels 24h", "/api/analytics/channels?window=24h", "channels"),
        ("analytics hash sizes", "/api/analytics/hash-sizes", "distribution"),
        ("analytics subpaths", "/api/analytics/subpaths", "subpaths"),
        ("analytics distance", "/api/analytics/distance", "topHops"),
        ("neighbor graph", "/api/analytics/neighbor-graph", "edges"),
    ]


def check_body(status, body, field):
    """Return an error string, or None when the answer holds data."""
    if status != 200:
        return "HTTP %d" % status
    try:
        data = json.loads(body)
    except ValueError:
        return "not JSON"
    if field is not None:
        data = data.get(field) if isinstance(data, dict) else None
    return None if data else "empty answer (%s)" % (field or "body")


class Client:
    """One keep-alive connection, so a sample holds no TCP handshake."""

    def __init__(self, port):
        self.conn = http.client.HTTPConnection("127.0.0.1", port, timeout=REQUEST_TIMEOUT)

    def get(self, path):
        """Return (status, body, ms, Retry-After seconds or None)."""
        t0 = time.perf_counter()
        try:
            self.conn.request("GET", path)
            res = self.conn.getresponse()
            body = res.read()
        except (OSError, http.client.HTTPException):
            self.conn.close()
            raise
        return res.status, body, (time.perf_counter() - t0) * 1000, res.getheader("Retry-After")


def measure(client, path, field, warm, retry_for=60):
    """Time one cold and `warm` repeated requests for one URL.

    202, and 429 or 503 with Retry-After, mean "still computing": they are
    asked again every POLL seconds, and the cold sample runs until the first
    complete answer: work moved to the background is not work saved.
    """
    out = {"cold": None, "warm": [], "bytes": 0, "retries": 0, "error": None}
    deadline = time.monotonic() + retry_for
    try:
        t0 = time.perf_counter()
        while True:
            status, body, ms, retry = client.get(path)
            waiting = status == 202 or (status in (429, 503) and retry is not None)
            if not waiting or time.monotonic() > deadline:
                break
            out["retries"] += 1
            time.sleep(POLL)
        if out["retries"]:
            ms = (time.perf_counter() - t0) * 1000
        out["cold"], out["bytes"] = ms, len(body)
        out["error"] = check_body(status, body, field)
        while not out["error"] and len(out["warm"]) < warm:
            status, body, ms, _ = client.get(path)
            out["warm"].append(ms)
            out["bytes"] = len(body)
            out["error"] = check_body(status, body, field)
    except (OSError, http.client.HTTPException) as e:
        out["error"] = "%s: %s" % (type(e).__name__, e)
    return out


def _win_process(pid):
    """(CPU seconds, peak working set in bytes) of a Windows process."""
    import ctypes
    from ctypes import wintypes as w

    class Counters(ctypes.Structure):
        _fields_ = [("cb", w.DWORD), ("faults", w.DWORD)] + [
            (n, ctypes.c_size_t) for n in ("peak", "ws", "qpp", "qp", "qpnp", "qnp", "pf", "ppf")]
    k32 = ctypes.WinDLL("kernel32", use_last_error=True)
    k32.OpenProcess.restype = w.HANDLE
    k32.GetProcessTimes.argtypes = [w.HANDLE] + [ctypes.POINTER(w.FILETIME)] * 4
    k32.K32GetProcessMemoryInfo.argtypes = [w.HANDLE, ctypes.POINTER(Counters), w.DWORD]
    k32.CloseHandle.argtypes = [w.HANDLE]
    handle = k32.OpenProcess(0x1000, False, pid)  # PROCESS_QUERY_LIMITED_INFORMATION
    if not handle:
        raise ctypes.WinError(ctypes.get_last_error())
    try:
        t = [w.FILETIME() for _ in range(4)]
        mem = Counters(cb=ctypes.sizeof(Counters))
        if not k32.GetProcessTimes(handle, *map(ctypes.byref, t)) or \
                not k32.K32GetProcessMemoryInfo(handle, ctypes.byref(mem), mem.cb):
            raise ctypes.WinError(ctypes.get_last_error())
        return sum((f.dwHighDateTime << 32 | f.dwLowDateTime) for f in t[2:]) / 1e7, mem.peak
    finally:
        k32.CloseHandle(handle)


def process_usage(pid):
    """(CPU seconds, peak resident bytes), or (None, None) where unsupported."""
    if os.name == "nt":
        return _win_process(pid)
    if not os.path.exists("/proc/%d/stat" % pid):
        return None, None
    fields = Path("/proc/%d/stat" % pid).read_text().rsplit(")", 1)[1].split()
    peak = re.search(r"VmHWM:\s+(\d+) kB", Path("/proc/%d/status" % pid).read_text())
    return (int(fields[11]) + int(fields[12])) / os.sysconf("SC_CLK_TCK"), int(peak.group(1)) * 1024


def settle(pid, limit=120):
    """Wait until startup work is done: 3 s in a row under 5% of one core.
    Returns whether that happened, or None where it cannot be measured."""
    if process_usage(pid)[0] is None:
        time.sleep(15)
        return None
    quiet, deadline = 0, time.monotonic() + limit
    while quiet < 3 and time.monotonic() < deadline:
        cpu, t0 = process_usage(pid)[0], time.monotonic()
        time.sleep(1)
        busy = (process_usage(pid)[0] - cpu) / (time.monotonic() - t0)
        quiet = quiet + 1 if busy < 0.05 else 0
    return quiet >= 3


def wait_ready(proc, port, facts, t0):
    """Return ms from launch to a fully loaded packet store."""
    client = Client(port)
    while time.monotonic() - t0 < START_TIMEOUT:
        if proc.poll() is not None:
            raise RuntimeError("server exited with code %d" % proc.returncode)
        try:
            if client.get("/api/healthz")[0] == 200:
                store = json.loads(client.get("/api/perf")[1])["packetStore"]
                if store.get("backgroundLoadFailed"):
                    raise RuntimeError("the packet store failed to load")
                if store.get("backgroundLoadComplete", True):
                    took = (time.monotonic() - t0) * 1000
                    # Two versions that hold different data cannot be compared.
                    if store["inMemory"] != facts["packets"]:
                        raise RuntimeError("store holds %s of %d packets; raise --store-mb"
                                           % (store["inMemory"], facts["packets"]))
                    observations = store.get("totalObservations")
                    if type(observations) is not int:
                        raise RuntimeError("/api/perf did not report an integer packetStore.totalObservations")
                    if observations != facts["observations"]:
                        raise RuntimeError("store holds %d of %d observations"
                                           % (observations, facts["observations"]))
                    return took
        except (OSError, http.client.HTTPException):
            pass
        time.sleep(0.1)
    raise RuntimeError("server not ready after %d s" % START_TIMEOUT)


def run_round(side, facts, args, log_path):
    run_dir = side["dir"]
    (run_dir / "config.json").write_text(json.dumps({
        "port": args.port, "dbPath": str(side["db"]),
        # The whole dataset fits, so both versions serve the same packets.
        "packetStore": {"maxMemoryMB": args.store_mb, "retentionHours": (args.days + 7) * 24,
                        "hotStartupHours": 0}}))
    with socket.socket() as s:
        # A leftover server would otherwise answer for this one.
        if s.connect_ex(("127.0.0.1", args.port)) == 0:
            raise SystemExit("error: port %d is in use; stop that server or pass --port" % args.port)
    env = {k: v for k, v in os.environ.items() if k not in ("GOMEMLIMIT", "GOGC", "DB_PATH")}
    with open(log_path, "w") as log:
        t0 = time.monotonic()
        proc = subprocess.Popen(
            [str(side["bin"] / ("server" + EXE)), "-config-dir", str(run_dir), "-db", str(side["db"]),
             "-port", str(args.port), "-public", str(side["src"] / "public")],
            cwd=run_dir, env=env, stdout=log, stderr=log)
        try:
            startup = wait_ready(proc, args.port, facts, t0)
            settled = settle(proc.pid)
            client = Client(args.port)
            results = {name: measure(client, path, field, args.warm)
                       for name, path, field in endpoints(facts)}
            if proc.poll() is not None:
                raise RuntimeError("server exited during the measurement")
            peak = process_usage(proc.pid)[1]
        except (RuntimeError, KeyError, ValueError) as e:
            raise SystemExit("error: %s: %r (log: %s)" % (side["ref"], e, log_path))
        finally:
            proc.terminate()
            try:
                proc.wait(30)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
    return {"startup_ms": startup, "peak_mib": peak and peak / 2 ** 20, "settled": settled,
            "endpoints": results}


def command(*args, **kwargs):
    """Run a command and return its output; on failure show what it said."""
    r = subprocess.run([str(a) for a in args], capture_output=True, **kwargs)
    if r.returncode:
        raise SystemExit("error: %s\n%s" % (" ".join(map(str, args)), r.stderr.decode(errors="replace")))
    return r.stdout


def git(*args):
    return command("git", "-C", ROOT, *args)


def prepare_source(ref, work):
    """Return (source dir, commit label, bin dir) for a ref or "worktree"."""
    if ref == "worktree":
        sha = git("rev-parse", "HEAD").decode().strip()
        dirty = git("status", "--porcelain", "--", "cmd", "internal", "public").strip()
        return ROOT, sha + (" + uncommitted changes" if dirty else ""), work / "bin-worktree"
    sha = git("rev-parse", "--verify", ref + "^{commit}").decode().strip()
    src = work / ("src-" + sha[:12])
    if not src.exists():
        tmp = work / ("tmp-" + sha[:12])
        shutil.rmtree(tmp, ignore_errors=True)
        with tarfile.open(fileobj=io.BytesIO(git("archive", sha, "cmd", "internal", "public"))) as tar:
            tar.extractall(tmp)
        tmp.rename(src)
    return src, sha, work / ("bin-" + sha[:12])


def build(ref, work):
    src, commit, out = prepare_source(ref, work)
    out.mkdir(parents=True, exist_ok=True)
    for cmd in ("server", "migrate"):
        target = out / (cmd + EXE)
        # Always build: Go's own cache makes a repeat cheap, and a binary kept
        # from an older toolchain would skew the comparison.
        print("building %s %s" % (ref, cmd), flush=True)
        subprocess.run(["go", "build", "-tags", GO_TAGS, "-trimpath", "-buildvcs=false", "-o", str(target), "."],
                       cwd=src / "cmd" / cmd, check=True, env={**os.environ, "CGO_ENABLED": "1"})
    return {"ref": ref, "commit": commit, "src": src, "bin": out}


def cpu_name():
    try:
        m = re.search(r"model name\s*:\s*(.+)", Path("/proc/cpuinfo").read_text())
        if m:
            return m.group(1)
    except OSError:
        pass
    return platform.processor() or platform.machine()


def parse_args(argv):
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--base", required=True, help="git ref to compare against, for example v3.20.0")
    p.add_argument("--head", default="worktree", help="git ref, or 'worktree' for the files as they are (default)")
    p.add_argument("--rounds", type=int, default=5)
    p.add_argument("--warm", type=int, default=30, help="repeated requests per endpoint per round")
    p.add_argument("--packets", type=int, default=50000)
    p.add_argument("--observations", type=int, default=500000)
    p.add_argument("--nodes", type=int, default=2000)
    p.add_argument("--observers", type=int, default=30)
    p.add_argument("--days", type=int, default=7)
    p.add_argument("--seed", type=int, default=1)
    p.add_argument("--port", type=int, default=13777)
    p.add_argument("--store-mb", type=int, default=4096, help="packetStore.maxMemoryMB")
    p.add_argument("--work", type=Path, default=WORK, help="builds and databases (default: %(default)s)")
    p.add_argument("--out", type=Path, default=ROOT / "test-results" / "api-bench")
    args = p.parse_args(argv)
    if args.rounds < 1 or args.warm < 1:
        p.error("--rounds and --warm must be at least 1")
    return args


def main(argv=None):
    args = parse_args(argv)
    args.work.mkdir(parents=True, exist_ok=True)
    args.out.mkdir(parents=True, exist_ok=True)
    sides = {"base": build(args.base, args.work), "head": build(args.head, args.work)}

    print("generating the dataset", flush=True)
    seed_db = args.work / "seed.db"
    seed_db.unlink(missing_ok=True)
    facts = dataset.generate(str(seed_db), seed=args.seed, epoch=int(time.time()), packets=args.packets,
                             observations=args.observations, nodes=args.nodes, observers=args.observers,
                             days=args.days)
    for name, side in sides.items():
        side["dir"] = args.work / ("run-" + name)
        shutil.rmtree(side["dir"], ignore_errors=True)
        side["dir"].mkdir()
        side["db"] = side["dir"] / "bench.db"
        shutil.copyfile(seed_db, side["db"])
        command(side["bin"] / ("migrate" + EXE), "-db", side["db"])
        dataset.finish_migrated(str(side["db"]))
        side["rounds"] = []

    for i in range(args.rounds):
        # Alternate who goes first, so a machine that slows down over time
        # does not count against one version.
        for name in (("base", "head") if i % 2 == 0 else ("head", "base")):
            print("round %d/%d %s" % (i + 1, args.rounds, name), flush=True)
            log = args.out / ("%s-round%d.log" % (name, i + 1))
            sides[name]["rounds"].append(run_round(sides[name], facts, args, log))

    result = {
        "date": time.strftime("%Y-%m-%d %H:%M UTC", time.gmtime()),
        "params": {**facts, "rounds": args.rounds, "warm": args.warm, "store_mb": args.store_mb},
        "environment": {"platform": platform.platform(), "cpu": cpu_name(), "cpus": os.cpu_count(),
                        "go": command("go", "version").decode().strip(),
                        "python": platform.python_version()},
        **{n: {k: s[k] for k in ("ref", "commit", "rounds")} for n, s in sides.items()}}
    result["comparison"] = stats.compare(result["base"], result["head"])
    (args.out / "results.json").write_text(json.dumps(result, indent=1), encoding="utf-8")
    (args.out / "report.md").write_text(stats.report(result), encoding="utf-8")
    for r in result["comparison"]:
        if r["verdict"] in (stats.SLOWER, stats.FASTER, stats.FAILED):
            print("%-7s %s %s" % (r["verdict"], r["name"], r["kind"]))
    print("report: %s" % (args.out / "report.md"))
    return stats.exit_status(result["comparison"])


if __name__ == "__main__":
    sys.exit(main())
