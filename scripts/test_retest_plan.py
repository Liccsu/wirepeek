"""Retest only verified failed plans, with fresh local evidence and no device access."""
import hashlib
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import retest_plan
from archive_plan import collect, publish
from mcp_plan import summary

SCRIPT = Path(retest_plan.__file__).resolve()


class RetestPlan(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.plan, self.result, self.tx, self.rx = (
            self.root / name for name in ("plan.json", "result.json", "tx.raw", "rx.raw"))
        self.archive = self.root / "failure.zip"
        self.output = self.root / "runs"
        self.step = dict(send="ONE", reply="READY", expect="READY", timeoutMs=3000)
        self.tx.write_bytes(b"ONE\n")
        self.rx.write_bytes(b"READY\nREADY\n")
        # A complete observation, with a timeout despite a matching reply.
        self.report = dict(schema="wirepeek.plan-result.v1", count=1, result="FAIL", stage="exchange",
                           artifacts="PRIVATE", executableSha256="a" * 64, peerEOF=True,
                           evidenceComplete=True, tx=summary(self.tx.read_bytes()), rx=summary(self.rx.read_bytes()),
                           steps=[dict(step=1, result="WAIT_TIMEOUT", beforeLine=1, timeoutMs=3000,
                                       sentBytes=4, observedLine=2)])

    def package(self, partial=False):
        self.plan.write_bytes(json.dumps(dict(schema="wirepeek.plan.v1", steps=[self.step]), indent=2).encode() + b"\n")
        self.report["planSha256"] = summary(self.plan.read_bytes())["sha256"]
        self.result.write_bytes(json.dumps(self.report).encode())
        outcome, files = collect(self.plan, self.result, self.tx, None if partial else self.rx)
        self.assertEqual(outcome, "insufficient" if partial else "consistent")
        publish(self.archive, files)

    def cli(self, code, *args):
        before = self.archive.read_bytes()
        proc = subprocess.run([sys.executable, "-B", SCRIPT, self.archive, *args], cwd=self.root,
                              capture_output=True, timeout=30)
        self.assertEqual(proc.returncode, code, (proc.stdout, proc.stderr))
        self.assertEqual(before, self.archive.read_bytes())
        self.assertEqual(proc.stderr, b"")
        for word in (b"ONE", b"READY", b"PRIVATE"):
            self.assertNotIn(word, proc.stdout)
        return json.loads(proc.stdout)

    def test_preview_only_and_offline_comparison(self):
        self.package()
        preview = self.cli(0)
        self.assertEqual(preview, dict(outcome="ready", count=1, baselineStage="exchange",
                         planSha256=self.report["planSha256"], archiveSha256=hashlib.sha256(self.archive.read_bytes()).hexdigest()))
        self.plan.unlink()
        args = ["--compare", self.result, self.tx, self.rx]
        self.assertEqual(self.cli(1, *args)["outcome"], "both_failed")
        self.report.pop("stage")
        self.report.update(result="PASS", executableSha256="b" * 64)
        row = self.report["steps"][0]
        row.update(result="PASS", matchLine=row.pop("observedLine"))
        self.result.write_bytes(json.dumps(self.report).encode())
        with patch("subprocess.Popen") as process, patch("socket.socket") as sock:
            result = retest_plan.retest(SimpleNamespace(archive=self.archive, compare=args[1:]))
            process.assert_not_called()
            sock.assert_not_called()
        self.assertEqual(result, dict(outcome="fail_to_pass", stages=["exchange", None],
                                      firstChangedStep=1, sameExecutable=False))
        self.assertEqual(self.cli(0, *args), result)
        self.tx.unlink()
        self.assertEqual(self.cli(1, *args), {"outcome": "insufficient"})
        self.rx.write_bytes(b"wrong")
        self.assertEqual(self.cli(2, *args), {"outcome": "invalid_evidence"})
        self.assertFalse(self.output.exists())

    def test_offline_comparison_requires_the_archived_plan_even_with_missing_evidence(self):
        args = ["--compare", self.result, self.tx, self.rx]
        for partial in (False, True):
            with self.subTest(partial=partial):
                self.package(partial=partial)
                # Equivalent JSON written by another invocation has a distinct digest.
                other = summary(self.plan.read_bytes().rstrip())["sha256"]
                self.result.write_bytes(json.dumps(dict(self.report, planSha256=other)).encode())
                self.assertEqual(self.cli(2, *args), {"outcome": "invalid_evidence"})
                self.archive.unlink()
        self.assertFalse(self.output.exists())

    def test_incomplete_or_invalid_archive_stops_before_startup(self):
        self.package(partial=True)
        args = ["--execute", "--wirepeek", "missing", "--output", self.output]
        self.assertEqual(self.cli(1, *args), {"outcome": "insufficient"})
        self.archive.write_bytes(self.archive.read_bytes()[:-1])
        self.assertEqual(self.cli(2, *args), {"outcome": "invalid_evidence"})
        self.assertFalse(self.output.exists())

    def test_explicit_execution_and_evidence_must_agree(self):
        self.package()
        for options in (["--execute"], ["--exec", "--wirepeek", "missing"], ["--output", self.output],
                        ["--compare", self.result, self.tx, self.rx, "--execute", "--wirepeek", "missing"]):
            proc = subprocess.run([sys.executable, "-B", SCRIPT, self.archive, *options],
                                  cwd=self.root, capture_output=True, timeout=10)
            self.assertEqual((proc.returncode, proc.stdout), (2, b""))
        self.assertFalse(self.output.exists())
        for changed in ("plan", "report", "stream"):
            with self.subTest(changed=changed):
                root = self.root / changed
                root.mkdir()
                report = dict(self.report, artifacts=str(root))
                saved = dict(report)
                if changed == "report":
                    saved["executableSha256"] = "b" * 64
                (root / "result.json").write_bytes(json.dumps(saved).encode())
                (root / "plan.json").write_bytes(self.plan.read_bytes() + (b" " if changed == "plan" else b""))
                (root / "tx.raw").write_bytes(self.tx.read_bytes() * (2 if changed == "stream" else 1))
                (root / "rx.raw").write_bytes(self.rx.read_bytes())
                args = SimpleNamespace(archive=self.archive, compare=None, execute=True, wirepeek="mock", output=root)
                with patch.object(retest_plan, "execute_plan", return_value=(report, root)) as run:
                    result = retest_plan.retest(args)
                    run.assert_called_once()
                self.assertEqual(result["outcome"], "invalid_evidence")
                self.assertNotIn("firstChangedStep", result)

    def test_startup_failure_preserves_plan(self):
        self.package()
        out = self.cli(1, "--execute", "--wirepeek", self.root / "missing", "--output", self.output)
        self.assertEqual(out["outcome"], "insufficient")
        self.assertEqual(out["candidateStage"], "startup")
        root = Path(out["artifacts"])
        self.assertEqual((root / "plan.json").read_bytes(), self.plan.read_bytes())
        self.assertFalse((root / "tx.raw").exists())
        self.assertNotIn("firstChangedStep", out)

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires packaged WirePeek")
    def test_real_retest_changed_result_and_repeated_failure(self):
        for late in (False, True):
            with self.subTest(late=late):
                if late:
                    self.step.update(late=True, timeoutMs=150)
                    row = self.report["steps"][0]
                    row.update(timeoutMs=150, lateLine=row.pop("observedLine"))
                self.package()
                original = self.plan.read_bytes()
                for path in (self.plan, self.result, self.tx, self.rx):
                    path.unlink()
                out = self.cli(int(late), "--execute", "--wirepeek", Path(os.environ["WIREPEEK_EXE"]).resolve(),
                               "--output", self.output)
                self.assertEqual(out["outcome"], "both_failed" if late else "fail_to_pass")
                self.assertEqual(out["firstChangedStep"], None if late else 1)
                root = Path(out["artifacts"])
                self.assertEqual(root.parent, self.output.resolve())
                self.assertEqual((root / "plan.json").read_bytes(), original)
                self.assertEqual((root / "tx.raw").read_bytes(), b"ONE\n")
                self.assertEqual((root / "rx.raw").read_bytes(), b"READY\nREADY\n")
                saved = self.cli(int(late), "--compare", root / "result.json", root / "tx.raw", root / "rx.raw")
                self.assertEqual(saved, {key: out[key] for key in saved})
                self.archive.unlink()
                self.tx.write_bytes(b"ONE\n")
                self.rx.write_bytes(b"READY\nREADY\n")
        self.assertEqual(len(list(self.output.iterdir())), 2)
