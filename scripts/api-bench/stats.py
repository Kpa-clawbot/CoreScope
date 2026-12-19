"""Statistics, verdicts and the markdown report. No I/O, so all of it is
covered by test_api_bench.py."""
import math
from statistics import median

THRESHOLD = 0.10
# Differences smaller than this are timer and scheduler noise, not a change
# anybody can notice. Unit: ms for times, MiB for memory.
MIN_DELTA = 1.0
MIN_ROUNDS = 5

# An answer this much smaller than the base's is different work, not a faster
# version of the same work.
SIZE_TOLERANCE = 0.05

SLOWER, FASTER, NOISE, SAME, FAILED = "slower", "faster", "within noise", "same", "FAILED"
SMALLER = "smaller answer"


def quantile(samples, q):
    """Nearest rank."""
    s = sorted(samples)
    return s[max(0, math.ceil(q * len(s)) - 1)]


def verdict(base, head):
    """Compare one lower-is-better metric, given one value per round.

    A change counts only when the medians differ by more than THRESHOLD and
    MIN_DELTA, and the rounds of the two sides do not overlap at all. With 5
    rounds a side, two equal versions separate like that in 1 of 126 metrics
    by chance (both directions together). Over the 77 metrics of a run that
    is likely to happen somewhere, so the threshold is needed as well, and a
    single surprising row deserves a second run.
    """
    if not base or not head or None in base or None in head:
        return FAILED
    b, h = median(base), median(head)
    if abs(h - b) <= max(THRESHOLD * b, MIN_DELTA):
        return SAME
    if min(head) > max(base):
        return SLOWER
    if max(head) < min(base):
        return FASTER
    return NOISE


def exit_status(rows):
    verdicts = [r["verdict"] for r in rows]
    return 2 if FAILED in verdicts else 1 if SLOWER in verdicts else 0


def sizes(side):
    """{endpoint: median answer size in bytes}"""
    return {n: median(r["endpoints"][n]["bytes"] for r in side["rounds"]) for n in side["rounds"][0]["endpoints"]}


def summarise(rounds):
    """{name: {cold, p50, p95}} as lists with one value per round.

    rounds is a list of {name: {"cold": ms, "warm": [ms], "error": str|None}}.
    A failed request turns that round's values into None: a fast error must
    never look like a fast answer.
    """
    out = {}
    for name in rounds[0]:
        rows = [r[name] for r in rounds]
        ok = [not r.get("error") for r in rows]
        out[name] = {
            "cold": [r["cold"] if k else None for r, k in zip(rows, ok)],
            "p50": [quantile(r["warm"], 0.5) if k else None for r, k in zip(rows, ok)],
            "p95": [quantile(r["warm"], 0.95) if k else None for r, k in zip(rows, ok)],
        }
    return out


METRICS = [("cold", "Cold"), ("p50", "Warm p50"), ("p95", "Warm p95")]


def compare(base, head):
    """Rows of (metric name, kind, base values, head values, verdict)."""
    rows = []
    for key, label, unit in (("startup_ms", "Startup", "ms"), ("peak_mib", "Peak memory", "MiB")):
        b, h = [r[key] for r in base["rounds"]], [r[key] for r in head["rounds"]]
        if None in b or None in h:
            continue  # not measurable on this platform
        rows.append({"name": label, "kind": unit, "base": b, "head": h, "verdict": verdict(b, h)})
    sb = summarise([r["endpoints"] for r in base["rounds"]])
    sh = summarise([r["endpoints"] for r in head["rounds"]])
    size_b, size_h = sizes(base), sizes(head)
    for name in sb:
        for kind, _ in METRICS:
            b, h = sb[name][kind], sh[name][kind]
            v = verdict(b, h)
            if v == FASTER and size_h[name] < size_b[name] * (1 - SIZE_TOLERANCE):
                v = SMALLER
            rows.append({"name": name, "kind": kind, "base": b, "head": h, "verdict": v})
    return rows


def _num(values):
    if not values or None in values:
        return "failed"
    m = median(values)
    return "%.0f" % m if m >= 100 else "%.1f" % m


def _delta(row):
    if row["verdict"] == FAILED:
        return "-"
    b, h = median(row["base"]), median(row["head"])
    return "%+.0f%%" % (100 * (h - b) / b) if b else "-"


def report(result):
    rows, p, env = result["comparison"], result["params"], result["environment"]
    count = {v: sum(r["verdict"] == v for r in rows) for v in (SLOWER, FASTER, SMALLER, NOISE, SAME, FAILED)}
    out = ["# API benchmark: %s vs %s" % (result["base"]["ref"], result["head"]["ref"]), "",
           "**%d slower, %d faster, %d failed**, %d quicker with a smaller answer, %d within noise, "
           "%d unchanged." % tuple(count[v] for v in (SLOWER, FASTER, FAILED, SMALLER, NOISE, SAME)), "",
           "| | Base | Head |", "|---|---|---|",
           "| Ref | `%s` | `%s` |" % (result["base"]["ref"], result["head"]["ref"]),
           "| Commit | `%s` | `%s` |" % (result["base"]["commit"], result["head"]["commit"]), "",
           "- Date: %s" % result["date"],
           "- Machine: %s, %s, %d logical CPUs" % (env["platform"], env["cpu"], env["cpus"]),
           "- Toolchain: %s, Python %s" % (env["go"], env["python"]),
           "- Dataset: seed %(seed)d, %(packets)d packets, %(observations)d observations, %(nodes)d nodes, "
           "%(observers)d observers, %(days)d days" % p,
           "- Runs: %(rounds)d rounds per version in alternating order, %(warm)d warm requests per endpoint "
           "per round, one request at a time" % p,
           *(["- **Fewer than %d rounds: the verdicts below are not reliable.**" % MIN_ROUNDS]
             if p["rounds"] < MIN_ROUNDS else []),
           "- Rounds where the server was still busy when measuring began: base %s, head %s" % tuple(
               "unknown" if any(r["settled"] is None for r in result[s]["rounds"])
               else sum(not r["settled"] for r in result[s]["rounds"]) for s in ("base", "head")), ""]
    general = [r for r in rows if r["kind"] in ("ms", "MiB")]
    if general:
        out += ["## Process", "", "| Metric | Base | Head | Change | Verdict |", "|---|---:|---:|---:|---|"]
        out += ["| %s (%s) | %s | %s | %s | %s |" % (r["name"], r["kind"], _num(r["base"]), _num(r["head"]),
                                                    _delta(r), r["verdict"]) for r in general] + [""]
    for kind, label in METRICS:
        out += ["## %s (ms)" % label, "", "| Endpoint | Base | Head | Change | Verdict |",
                "|---|---:|---:|---:|---|"]
        out += ["| %s | %s | %s | %s | %s |" % (r["name"], _num(r["base"]), _num(r["head"]), _delta(r),
                                               r["verdict"]) for r in rows if r["kind"] == kind] + [""]
    size_b, size_h = sizes(result["base"]), sizes(result["head"])
    out += ["## Answer size (KiB)", "", "| Endpoint | Base | Head | Change |", "|---|---:|---:|---:|"]
    out += ["| %s | %.1f | %.1f | %s |" % (
        n, b / 1024, size_h[n] / 1024, "%+.0f%%" % (100 * (size_h[n] - b) / b) if b else "-")
        for n, b in size_b.items()] + [""]
    errors = sorted({"- %s, %s: %s" % (side, name, e["error"]) for side in ("base", "head")
                     for r in result[side]["rounds"] for name, e in r["endpoints"].items() if e.get("error")})
    if errors:
        out += ["## Failures", ""] + errors + [""]
    waited = sorted({"- %s, %s" % (side, name) for side in ("base", "head")
                     for r in result[side]["rounds"] for name, e in r["endpoints"].items() if e["retries"]})
    if waited:
        out += ["## Not ready at the first request", "",
                "These answered 202, 429 or 503 first. Their cold time includes the wait for the first "
                "complete answer, asked for every 0.25 s.", ""] + waited + [""]
    out += ["## Reading this report", "",
            "Values are medians over the rounds. **Cold** is the first request for that URL after a server "
            "start; the operating system's file cache is not cleared, and the server precomputes some "
            "analytics itself, so those are already warm. **Warm** repeats the same request. "
            "\"slower\" and \"faster\" need a change of more than %d%% and %g ms (or MiB), with no overlap "
            "between the rounds of the two versions; \"within noise\" passed the first test and not the "
            "second. \"%s\" was quicker, but returned over %d%% less data, so it is not counted as faster." % (
                THRESHOLD * 100, MIN_DELTA, SMALLER, SIZE_TOLERANCE * 100), ""]
    return "\n".join(out)
