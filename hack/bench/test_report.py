import json
import tempfile
import unittest
from datetime import date
from pathlib import Path

import report


class ReportTest(unittest.TestCase):
    def test_noise_and_significance(self):
        signal = ("+8%", "p=0.001")
        self.assertEqual(report.classify(8, 2, signal, 10), "Slower")
        self.assertEqual(report.classify(-8, 2, ("-8%", "p=0.002"), 10), "Faster")
        self.assertEqual(report.classify(8, 11, signal, 10), "Noisy")
        self.assertEqual(report.classify(8, 2, signal, 4), "Low n")
        self.assertEqual(report.classify(8, 2, ("~", "p=0.7"), 10), "—")
        self.assertEqual(report.classify(2, 2, signal, 10), "—")
        self.assertEqual(report.classify(None, 0, None, 0), "New")
        self.assertAlmostEqual(report.cv([90, 100, 110]), 10)

    def test_history_uses_complete_utc_days_and_matching_machines(self):
        with tempfile.TemporaryDirectory() as tmp:
            for day, cpu in [(1, "a"), (2, "a"), (5, "b"), (8, "a"), (9, "a")]:
                directory = Path(tmp) / str(day)
                directory.mkdir()
                snapshot = dict(date=date(2026, 1, day).isoformat(),
                                machine={"cpu": cpu}, medians={"case": day})
                (directory / "daily.json").write_text(json.dumps(snapshot))
            days, history = report.daily_history(Path(tmp), date(2026, 1, 9), {"cpu": "a"})
            self.assertEqual(len(days), 7)
            self.assertEqual(sorted(history), ["2026-01-02", "2026-01-08"])

    def test_new_protocol_case(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "benchstat.csv"
            path.write_text("pkg: github.com/nekomeowww/rc/internal/datad/sshserver\n"
                            ",sec/op,CI\nSSH/Exec-2,0.002,3%\n")
            tests = report.comparisons(path)
            machine = {"goos": "linux", "goarch": "amd64", "go": "test"}
            head = {"internal/datad/sshserver/SSH/Exec-2": [[2000000, 0, 0]] * 10}
            body = report.render(head, {"old": [[1, 0, 0]]}, tests, [], {}, machine)
            for fragment in ("ssh/Exec", "±3%", "New", "0/7 main days", "Missing from head"):
                self.assertIn(fragment, body)

    def test_parse_and_render(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "samples"
            path.write_text("goos: linux\ngoarch: amd64\npkg: example\n"
                            "BenchmarkCall-2 12 120 ns/op 32 B/op 1 allocs/op\n" * 10)
            machine, head = report.read_samples(path)
            path.write_text("pkg: example\n,sec/op,CI,sec/op,CI,vs base,P\n"
                            "Call-2,1e-7,1%,1.2e-7,2%,+20%,p=0.001 n=10\n")
            tests = report.comparisons(path)
            key = "example/Call-2"
            machine["go"] = "test"
            body = report.render(head, {key: [[100, 16, 1]] * 10}, tests,
                                 ["2026-01-01"], {"2026-01-01": {key: 80}}, machine)
            for fragment in ("+20.0%", "Slower", "p=0.001", "+50.0%", "16 → 32", "±2%"):
                self.assertIn(fragment, body)
            standalone = report.render(head, {}, {}, [], {}, machine)
            self.assertIn("no PR comparison", standalone)
            self.assertNotIn("Slower |", standalone)
