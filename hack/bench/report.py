"""Render a GitHub summary from Go samples and benchstat CSV (stdlib only)."""

import csv
import json
import os
import re
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path
from statistics import mean, median, stdev, variance


def read_samples(path):
    samples, machine = {}, {}
    for line in path.read_text().splitlines():
        key, _, value = line.partition(": ")
        if key in ("goos", "goarch", "cpu"):
            if machine.setdefault(key, value) != value:
                raise ValueError(f"Mixed {key} in {path}")
        if key == "pkg":
            package = value.removeprefix("github.com/nekomeowww/rc/")
        parts = line.split()
        if not line.startswith("Benchmark") or len(parts) < 8 or not parts[1].isdigit():
            continue
        name = package + "/" + parts[0].removeprefix("Benchmark")
        metrics = dict(zip(parts[3::2], map(float, parts[2::2])))
        samples.setdefault(name, []).append([metrics[k] for k in ("ns/op", "B/op", "allocs/op")])
    if not samples:
        raise ValueError(f"No benchmarks in {path}")
    return machine, samples


def comparisons(path):
    # benchstat emits one CSV table per package and unit. A new package
    # can have a single column even when two input files were supplied.
    tests = {}
    unit = None
    with path.open() as source:
        for row in csv.reader(source):
            if not row:
                continue
            if row[0].startswith("pkg: "):
                unit = None
                package = row[0].removeprefix("pkg: ").removeprefix("github.com/nekomeowww/rc/")
            elif not row[0] and row[1] in ("sec/op", "B/op", "allocs/op"):
                unit = row[1]
            elif unit == "sec/op" and row[0] and row[0] != "geomean":
                name = package + "/" + row[0]
                if len(row) == 7 and row[-1].startswith("p="):
                    tests[name] = (row[5], row[6].split()[0], row[4])
                elif len(row) == 7 and row[3]:
                    tests[name] = ("~", "—", row[4])
                elif len(row) == 3:
                    tests[name] = ("~", "—", row[2])
    return tests


def cv(values):
    if len(values) < 2:
        return None
    return 100 * stdev(values) / mean(values) if any(values) else 0


def percent(value):
    return "—" if value is None else f"{value:.1f}%"


def delta(old, new):
    if not old:
        return None
    return 100 * (new / old - 1)


def duration(ns):
    if ns is None:
        return "—"
    if ns >= 1e6:
        return f"{ns/1e6:.3g} ms"
    if ns >= 1e3:
        return f"{ns/1e3:.3g} µs"
    return f"{ns:.3g} ns"


def daily_history(directory, today, machine):
    days = [(today - timedelta(days=i)).isoformat() for i in range(7, 0, -1)]
    daily = {}
    for path in sorted(directory.glob("*/daily.json")):
        data = json.loads(path.read_text())
        if data["date"] in days and data["machine"] == machine:
            daily[data["date"]] = data["medians"]
    return days, daily


def classify(change, noise, test, n):
    if change is None:
        return "New"
    if n < 6:
        return "Low n"
    if noise > 10:
        return "Noisy"
    if not test or test[0] in ("~", "") or abs(change) < 5:
        return "—"
    return "Slower" if change > 0 else "Faster"


def render(head, base, tests, days, daily, machine):
    rows, details, memory, trend, datad = [], [], [], [], []
    for name, samples in sorted(head.items()):
        old = base.get(name, [])
        times = [r[0] for r in samples]
        before = [r[0] for r in old]
        now = median(times)
        prev = median(before) if old else None
        diff = delta(prev, now)
        noise = max(cv(times) or 0, cv(before) or 0)
        test = tests.get(name)
        status = classify(diff, noise, test, min(len(times), len(before))) if base else "Baseline"
        series = [daily.get(day, {}).get(name) for day in days]
        recent = [x for x in series if x is not None]
        ref = median(recent) if recent else None
        vs_main = delta(ref, now)
        label = re.sub(r"-\d+$", "", name).removeprefix("internal/").removeprefix("pkg/k8s/")
        label = re.sub(r"^datad/(envd|execd|ssh)server/(Envd|Execd|SSH)/", r"\1/", label)
        label = "`" + label.replace("|", "\\|").replace("`", "") + "`"
        change = "—" if diff is None else f"{diff:+.1f}%"
        history = "—" if vs_main is None else f"{duration(ref)} ({vs_main:+.1f}%, {len(recent)}d)"
        row = f"| {label} | {duration(prev)} | {duration(now)} | {change} | {percent(cv(times))} | {history} | {status} |"
        rows.append((status, abs(diff or 0), row))
        if name.startswith("internal/datad/"):
            datad.append(row)
        p = test[1] if test else "—"
        ci = "±" + test[2] if test and test[2].endswith("%") else "—"
        var = f"{variance(times):.3g}" if len(times) > 1 else "—"
        details.append(f"| {label} | {len(before)}/{len(times)} | {percent(cv(before))} | {percent(cv(times))} | {var} | {ci} | {p} |")
        cells = []
        for idx in (1, 2):
            value = median(r[idx] for r in samples)
            origin = f"{median(r[idx] for r in old):g}" if old else "—"
            cells.append(f"{origin} → {value:g}")
        memory.append(f"| {label} | {' | '.join(cells)} |")
        trend.append(f"| {label} | " + " | ".join(map(duration, series)) + f" | {percent(cv(recent))} |")

    def count(status):
        return sum(s == status for s, _, _ in rows)

    base_sha = os.getenv("BASE_SHA", "base")[:8]
    head_sha = os.getenv("HEAD_SHA", "head")[:8]
    title = f"`{base_sha}` → `{head_sha}`" if base_sha else f"`{head_sha}`"
    lines = [
        "## rc · Go benchmarks",
        f"{title} · {len(rows)} cases · **{count('Slower')} slower** · {count('Faster')} faster · "
        f"{count('Noisy')} noisy · {count('New')} new · {len(daily)}/7 main days",
        "",
        f"{machine['goos']}/{machine['goarch']} · {machine.get('cpu', 'unknown CPU')} · {machine['go']} · "
        f"[Run & raw data]({os.getenv('RUN_URL', '.')})",
        "",
    ]
    if not base:
        lines[1] = f"{title} · {len(rows)} cases · main history {len(daily)}/7 days · no PR comparison"
    if base.keys() - head.keys():
        missing = sorted(base.keys() - head.keys())
        lines.extend(["Missing from head: " + ", ".join(f"`{x}`" for x in missing), ""])
    header = ["| Benchmark | Base | Head | Δ | Head CV | Main 7d (Δ, days) | Signal |",
              "|---|---:|---:|---:|---:|---:|---|"]
    priority = ["Slower", "Noisy", "Faster", "Low n", "New", "—", "Baseline"]
    top = sorted(rows, key=lambda r: (priority.index(r[0]), -r[1]))[:5]
    lines.extend(header + [r[2] for r in top])
    if datad:
        lines.extend(["", f"**Data plane** · {len(datad)} loopback cases across envd, execd and SSH. "
                      "Includes client and server work. See the first table below."])
    lines.extend(["", "Time/op medians. Lower is better. Slower/faster requires ≥5% and a benchstat signal "
                  "(α=0.05, ≥6 samples per side). CV >10% on either side takes priority. Advisory only.",
                  "", "Main uses the median of matching daily medians for the previous seven full UTC days. "
                  "Missing days stay blank. No matching history means no trend estimate."])

    def section(title, table, body):
        lines.extend(["", f"<details><summary>{title}</summary>", "", *table, *body, "", "</details>"])

    if datad:
        section(f"Data plane · {len(datad)} loopback benchmarks", header, datad)
    rest = [r[2] for r in rows if r[2] not in datad]
    if rest:
        section("Other timings" if datad else "All timings", header, rest)
    section("Samples and noise · CV = sample SD / mean", [
        "| Benchmark | n base/head | Base CV | Head CV | Head variance (ns²) | Head CI (95%) | p-value |",
        "|---|---:|---:|---:|---:|---:|---:|"], details)
    section("Memory · base → head", ["| Benchmark | B/op | allocs/op |", "|---|---:|---:|"], memory)
    if daily:
        section("Daily main · UTC", ["| Benchmark | " + " | ".join(d[5:] for d in days) + " | Daily CV |",
                                     "|---|" + "---:|" * (len(days) + 1)], trend)
    return "\n".join(lines) + "\n"


def main(directory):
    machine, head = read_samples(directory / "head.txt")
    base = {}
    if (directory / "base.txt").exists():
        other, base = read_samples(directory / "base.txt")
        if other != machine:
            raise ValueError("Base and head ran on different machines")
    machine.update(go=os.environ["GO_VERSION"], profile="go-200ms-v1")
    today = datetime.now(timezone.utc).date()
    days, daily = daily_history(directory / "history", today, machine)
    snapshot = dict(date=today.isoformat(), machine=machine, sha=os.getenv("HEAD_SHA"),
                    medians={k: median(x[0] for x in v) for k, v in head.items()})
    (directory / "daily.json").write_text(json.dumps(snapshot, indent=2))
    report = render(head, base, comparisons(directory / "benchstat.csv"), days, daily, machine)
    (directory / "report.md").write_text(report)
    if len(report.encode()) > 60000:
        report = report.split("<details>")[0] + "\nSee the run artifact for full tables.\n"
    (directory / "comment.md").write_text(report)


if __name__ == "__main__":
    main(Path(sys.argv[1]))
