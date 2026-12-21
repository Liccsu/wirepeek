"""Verify only explicitly supplied plan evidence, including real MCP output."""
import copy
import hashlib
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from verify_plan import verify

SCRIPT = Path(__file__).resolve().with_name("verify_plan.py")


def sha(data):
    return hashlib.sha256(data).hexdigest()


def summary(data):
    return dict(bytes=len(data), sha256=sha(data))


class VerifyPlan(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        self.paths = [root / name for name in ("plan.json", "result.json", "tx.raw", "rx.raw")]
        self.plan, self.result, self.tx, self.rx = self.paths
        self.steps = [
            dict(send="status", reply="READY", expect="READY", timeoutMs=3000),
            dict(send="ONCE", reply="迟到", expect="READY", timeoutMs=150, late=True),
            dict(send="last", reply="OK", expect="OK", timeoutMs=3000),
        ]
        self.save_plan()
        self.tx.write_bytes(b"status\nONCE\n")
        self.rx.write_bytes("READY\nREADY\n迟到\n".encode())
        self.report = dict(schema="wirepeek.plan-result.v1", result="FAIL", stage="exchange",
                           count=3, peerEOF=True, evidenceComplete=True, artifacts="PRIVATE",
                           planSha256=sha(self.plan.read_bytes()), executableSha256="f" * 64,
                           tx=summary(self.tx.read_bytes()), rx=summary(self.rx.read_bytes()),
                           steps=[dict(step=1, result="PASS", timeoutMs=3000, beforeLine=1,
                                       sentBytes=7, matchLine=2),
                                  dict(step=2, result="WAIT_TIMEOUT", timeoutMs=150, beforeLine=2,
                                       sentBytes=5, lateLine=3)])
        self.write(self.report)

    def save_plan(self):
        self.plan.write_bytes(json.dumps(dict(schema="wirepeek.plan.v1", steps=self.steps)).encode())

    def write(self, report):
        self.result.write_bytes(json.dumps(report).encode())

    def cli(self, code, paths=None):
        before = {p: p.read_bytes() for p in self.paths if p.is_file()}
        proc = subprocess.run([sys.executable, "-B", SCRIPT, *(paths or self.paths)],
                              capture_output=True, timeout=10)
        self.assertEqual(proc.returncode, code, (proc.stdout, proc.stderr))
        self.assertEqual(proc.stderr, b"")
        for secret in (b"PRIVATE", b"READY", b"ONCE", b".raw"):
            self.assertNotIn(secret, proc.stdout)
        for path, data in before.items():
            self.assertEqual(path.read_bytes(), data)
        out = json.loads(proc.stdout)
        self.assertEqual(out["outcome"], ["consistent", "insufficient", "invalid_evidence"][code])
        if code:
            self.assertEqual(set(out), {"outcome"})
        return out

    def test_verified_timeout_and_missing_recording(self):
        self.assertEqual(self.cli(0)["result"], "FAIL")
        self.rx.unlink()
        self.cli(1)
        self.assertFalse(self.rx.exists())

    def test_missing_tx_does_not_hide_corrupt_rx(self):
        self.tx.unlink()
        self.cli(1)
        self.rx.write_bytes(b"x" + self.rx.read_bytes()[1:])
        self.cli(2)

    def test_no_embedded_paths_process_or_socket(self):
        self.report["artifacts"] = str(self.result.parent / "PRIVATE")
        self.write(self.report)
        with patch("builtins.open", wraps=open) as reader, patch("subprocess.Popen") as start, \
                patch("socket.socket") as socket:
            self.assertEqual(verify(*self.paths)["result"], "FAIL")
        self.assertEqual([Path(call.args[0]) for call in reader.call_args_list], self.paths)
        start.assert_not_called()
        socket.assert_not_called()

    def test_verified_shutdown_failure_and_missing_step(self):
        self.steps = self.steps[:1]
        self.save_plan()
        self.tx.write_bytes(b"status\n")
        self.rx.write_bytes(b"READY\nREADY\n")
        r = self.report
        r.update(stage="shutdown", error="RuntimeError", count=1, steps=r["steps"][:1],
                 planSha256=sha(self.plan.read_bytes()), tx=summary(self.tx.read_bytes()), rx=summary(self.rx.read_bytes()))
        self.write(r)
        self.assertEqual(self.cli(0)["result"], "FAIL")
        r.pop("error")
        r.update(stage="report", reportError="FileExistsError")
        self.write(r)
        self.assertEqual(self.cli(0)["result"], "FAIL")
        r.pop("reportError")
        r.pop("stage")
        r.update(result="PASS")
        self.write(r)
        self.assertEqual(self.cli(0)["result"], "PASS")
        original = self.steps[0]
        for change in (dict(expect="different"), dict(late=True)):
            self.steps[0] = {**original, **change}
            self.save_plan()
            self.write({**r, "planSha256": sha(self.plan.read_bytes())})
            self.cli(2)
        self.steps = [original, original]
        self.save_plan()
        self.write({**r, "count": 2, "planSha256": sha(self.plan.read_bytes())})
        self.cli(2)

    def test_incomplete_is_not_verified(self):
        r = self.report
        r.update(evidenceComplete=False, peerEOF=False, stage="disconnect", error="RuntimeError",
                 partial=dict(tx=r.pop("tx"), rx=r.pop("rx")))
        self.write(r)
        self.cli(1)
        r["result"] = "PASS"
        self.write(r)
        self.cli(2)

    def test_incomplete_after_exchange(self):
        r = self.report
        r.update(evidenceComplete=False, error="OSError", partial=dict(tx=r.pop("tx"), rx=r.pop("rx")))
        rows = r["steps"]
        for stage in ("disconnect", "verify"):
            self.write({**r, "stage": stage, "peerEOF": True})
            self.cli(1)
            self.write({**r, "stage": stage, "peerEOF": False})
            self.cli(1 if stage == "disconnect" else 2)
            no_line = dict(rows[-1])
            no_line.pop("lateLine")
            for bad in (rows[:1], [rows[0], no_line], [rows[0], dict(step=2, result="ERROR")]):
                self.write({**r, "stage": stage, "steps": bad})
                self.cli(2)

    def test_changed_plan_and_streams_even_if_rehashed(self):
        self.plan.write_bytes(self.plan.read_bytes() + b" ")
        self.cli(2)
        self.save_plan()
        for key, path, change in [
            ("tx", self.tx, b"status\nONCE\nONCE\n"),
            ("tx", self.tx, b"status\nONCE\nlast\n"),
            ("tx", self.tx, b"status\r\nONCE\n"),
            ("rx", self.rx, b"x" + self.rx.read_bytes()[1:]),
            ("rx", self.rx, self.rx.read_bytes()[6:]),
        ]:
            original = path.read_bytes()
            path.write_bytes(change)
            self.write(self.report)
            self.cli(2)
            self.write({**self.report, key: summary(change)})
            self.cli(2)
            path.write_bytes(original)

    def test_report_contradictions(self):
        for target, changes in [
            (None, dict(peerEOF=False)), (None, dict(count=3.0)), (None, dict(executableSha256="xyz")),
            (None, dict(result="PASS")), (None, dict(path="PRIVATE")), (None, dict(stage="report")),
            (0, dict(step=True)), (0, dict(matchLine=1)), (0, dict(timeoutMs=3001)),
            (1, dict(beforeLine=1)), (1, dict(lateLine=2)), (1, dict(sentBytes=4)),
            (1, dict(observedLine=3)), (1, dict(result="PASS", matchLine=3)),
        ]:
            r = copy.deepcopy(self.report)
            (r if target is None else r["steps"][target]).update(changes)
            self.write(r)
            self.cli(2)
        self.report["steps"].append(dict(step=3, beforeLine=3, sentBytes=5, timeoutMs=3000,
                                         result="PASS", matchLine=4))
        self.write(self.report)
        self.cli(2)

    def test_invalid_files(self):
        data = self.result.read_bytes()
        for bad in [data + b"{}", b"[" * 2000, b" " * 65536 + data, b"\xff",
                    data.replace(b'"step":', b'"step": 1,"step":', 1)]:
            self.result.write_bytes(bad)
            self.cli(2)
        self.write(self.report)
        self.tx.write_bytes(b"x" * 8193)
        self.cli(2)
        if os.name != "nt":
            self.tx.unlink()
            self.tx.symlink_to(self.rx)
            self.cli(2)
            self.tx.unlink()
            os.mkfifo(self.tx)
            self.cli(2)

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires packaged WirePeek")
    def test_real_plan_reports(self):
        for mode in ("late", "mismatch", "success"):
            self.steps[1]["late"] = mode == "late"
            if mode == "success":
                self.steps[1].update(reply="READY", timeoutMs=3000)
            self.save_plan()
            proc = subprocess.run([sys.executable, "-B", SCRIPT.with_name("mcp_plan.py"), self.plan,
                                   "--execute", "--wirepeek", os.environ["WIREPEEK_EXE"],
                                   "--output", self.plan.parent], capture_output=True, timeout=30)
            self.assertEqual(proc.returncode, 0 if mode == "success" else 1, proc.stderr)
            root = Path(json.loads(proc.stdout)["artifacts"])
            self.assertEqual(self.cli(0, [self.plan, root / "result.json", root / "tx.raw", root / "rx.raw"])["result"],
                             "PASS" if mode == "success" else "FAIL")
