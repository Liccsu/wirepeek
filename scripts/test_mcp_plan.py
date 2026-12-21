"""A plan has no authority to select a device, process, endpoint or file."""
import hashlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest.mock import patch

import mcp_plan

SCRIPT = Path(__file__).with_name("mcp_plan.py").resolve()


def digest(data):
    return hashlib.sha256(data).hexdigest()


class LoopbackPlan(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.path = self.root / "plan.json"
        self.output = self.root / "runs"
        self.steps = [
            dict(send="status", expect="READY", reply="READY", timeoutMs=3000),
            dict(send="ONCE", expect="READY", reply="READY", timeoutMs=3000),
            dict(send="读取", expect="OK.*", reply="OK.*", timeoutMs=3000),
        ]

    def encode(self):
        return json.dumps(dict(schema="wirepeek.plan.v1", steps=self.steps)).encode()

    def invoke(self, *args, raw=None, code=0):
        data = raw if raw is not None else self.encode()
        self.path.write_bytes(data)
        proc = subprocess.run([sys.executable, "-B", SCRIPT, self.path, "--output", self.output, *args],
                              cwd=self.root, capture_output=True, timeout=30)
        self.assertEqual(proc.returncode, code, (proc.stdout, proc.stderr))
        self.assertEqual(self.path.read_bytes(), data)
        self.assertNotIn(b"ONCE", proc.stdout + proc.stderr)
        return json.loads(proc.stdout)

    def test_preview_does_not_execute(self):
        report = self.invoke("--wirepeek", "missing")
        self.assertEqual(report["result"], "VALID")
        self.assertEqual(report["planSha256"], digest(self.encode()))
        self.assertFalse(self.output.exists())

    def test_reject_entire_plan_before_launch(self):
        good = self.encode()
        for bad in [good + b"{}", b" " * 65536 + good, b"[" * 2000,
                    good.replace(b'"schema"', b'"address":"remote","schema"'),
                    good.replace(b'"send"', b'"send":"duplicate","send"', 1),
                    good.replace(b'"wirepeek.plan.v1"', b'"wirepeek.plan.v2"'),
                    good.replace(b"status", b"\xff"), good.replace(b"status", b"\\ud800")]:
            self.assertEqual(self.invoke("--execute", "--wirepeek", "missing", raw=bad, code=2)["stage"], "plan")
        for fields in [dict(send="bad\ninput"), dict(reply=""), dict(expect="  "), dict(expect="温" * 80 + "x"),
                       dict(timeoutMs=True), dict(timeoutMs=99.5), dict(timeoutMs=0), dict(timeoutMs=5001),
                       dict(late=1), dict(port=23), dict(tool="send"), dict(ending="raw")]:
            self.steps[-1] = dict(self.steps[0], **fields)
            self.assertEqual(self.invoke("--execute", "--wirepeek", "missing", code=2)["stage"], "plan")
        for n in (0, 17):
            self.steps = [dict(send="a", reply="b", expect="b", timeoutMs=100)] * n
            self.invoke("--execute", "--wirepeek", "missing", code=2)
        self.assertFalse(self.output.exists())

    def test_report_collision_preserves_original_and_startup_failure(self):
        self.path.write_bytes(self.encode())
        (self.root / "result.json").write_bytes(b"keep")
        out = io.StringIO()
        with patch.object(sys, "argv", [str(SCRIPT), str(self.path), "--execute",
                                       "--wirepeek", str(self.root / "missing")]), \
                patch.object(tempfile, "mkdtemp", return_value=str(self.root)), redirect_stdout(out):
            self.assertEqual(mcp_plan.main(), 1)
        report = json.loads(out.getvalue())
        self.assertEqual((report["stage"], report["error"]), ("startup", "FileNotFoundError"))
        self.assertEqual(report["reportError"], "FileExistsError")
        self.assertEqual((self.root / "result.json").read_bytes(), b"keep")

    def test_reject_non_regular_files(self):
        self.path.write_bytes(self.encode())
        fifo = self.root / "fifo"
        paths = [self.root]
        if os.name != "nt":
            os.mkfifo(fifo)
            link = self.root / "link"
            link.symlink_to(self.path)
            paths.extend([fifo, link])
        for path in paths:
            proc = subprocess.run([sys.executable, "-B", SCRIPT, path], timeout=5, capture_output=True)
            self.assertEqual(proc.returncode, 2)
            self.assertEqual(json.loads(proc.stdout)["stage"], "plan")

    def run_plan(self, code=0):
        exe = Path(os.environ["WIREPEEK_EXE"]).resolve(strict=True)
        report = self.invoke("--execute", "--wirepeek", exe, code=code)
        root = Path(report["artifacts"])
        self.assertEqual(root.parent, self.output.resolve())
        self.assertEqual(json.loads((root / "result.json").read_bytes()), report)
        self.assertEqual(report["schema"], "wirepeek.plan-result.v1")
        self.assertEqual(report["planSha256"], digest(self.encode()))
        self.assertEqual(report["executableSha256"], digest(exe.read_bytes()))
        for key in ("rx", "tx"):
            raw = (root / (key + ".raw")).read_bytes()
            self.assertEqual(report[key], dict(bytes=len(raw), sha256=digest(raw)))
        self.assertTrue(report["peerEOF"] and report["evidenceComplete"])
        return report, root

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires packaged WirePeek")
    def test_success_then_timeout(self):
        passed, first = self.run_plan()
        self.assertEqual(passed["result"], "PASS")
        self.assertEqual([step["matchLine"] for step in passed["steps"]], [2, 3, 4])
        self.assertEqual([step["sentBytes"] for step in passed["steps"]], [7, 5, 7])
        self.assertEqual((first / "rx.raw").read_bytes(), b"READY\nREADY\nREADY\nOK.*\n")
        self.steps[1].update(late=True, timeoutMs=150)
        failed, root = self.run_plan(code=1)
        self.assertNotEqual(first, root)
        self.assertEqual(failed["result"], "FAIL")
        self.assertEqual([step["result"] for step in failed["steps"]], ["PASS", "WAIT_TIMEOUT"])
        second = failed["steps"][1]
        self.assertEqual((second["beforeLine"], second["lateLine"], second["sentBytes"]), (2, 3, 5))
        self.assertNotIn("matchLine", second)
        self.assertEqual((root / "rx.raw").read_bytes(), b"READY\nREADY\nREADY\n")
        self.assertEqual((root / "tx.raw").read_bytes(), b"status\nONCE\n")
        self.assertEqual((first / "tx.raw").read_bytes(), "status\nONCE\n读取\n".encode())

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires packaged WirePeek")
    def test_literal_case_sensitive_whole_line(self):
        for expect, reply in [("READY.*", "READY-other"), ("READY", "ready"),
                              ("READY", "xREADY"), ("READY", "READYx")]:
            with self.subTest(expect=expect, reply=reply):
                self.steps[0].update(expect=expect, reply=reply, timeoutMs=150)
                failed, root = self.run_plan(code=1)
                self.assertEqual([step["result"] for step in failed["steps"]], ["WAIT_TIMEOUT"])
                self.assertEqual(failed["steps"][0]["observedLine"], 2)
                self.assertNotIn("lateLine", failed["steps"][0])
                self.assertEqual((root / "rx.raw").read_bytes(), b"READY\n" + reply.encode() + b"\n")
                self.assertEqual((root / "tx.raw").read_bytes(), b"status\n")

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires packaged WirePeek")
    def test_extra_write_retains_partial_evidence(self):
        self.steps = self.steps[:1]
        self.path.write_bytes(self.encode())
        out = io.StringIO()
        exchange = mcp_plan.exchange

        def extra(call, *args):
            result = exchange(call, *args)
            call("send", mode="ascii", ending="lf", data="X")
            return result

        with patch.object(sys, "argv", [str(SCRIPT), str(self.path), "--execute", "--wirepeek",
                                       os.environ["WIREPEEK_EXE"], "--output", str(self.output)]), \
                patch.object(mcp_plan, "exchange", extra), redirect_stdout(out):
            self.assertEqual(mcp_plan.main(), 1)
        report = json.loads(out.getvalue())
        self.assertEqual(report["stage"], "disconnect")
        self.assertFalse(report["evidenceComplete"])
        self.assertFalse(report["peerEOF"])
        root = Path(report["artifacts"])
        from archive_plan import collect, publish
        from verify_plan_archive import verify

        outcome, files = collect(self.path, root / "result.json", root / "tx.raw", root / "rx.raw")
        self.assertEqual(outcome, "insufficient")
        archive = root / "failure.zip"
        publish(archive, files)
        self.assertEqual(verify(archive.read_bytes()), "insufficient")
        for key, raw in (("tx", b"status\nX\n"), ("rx", b"READY\nREADY\n")):
            self.assertEqual((root / (key + ".raw")).read_bytes(), raw)
            self.assertEqual(files[key + ".raw"], raw)
            self.assertEqual(report["partial"][key], dict(bytes=len(raw), sha256=digest(raw)))

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires packaged WirePeek")
    def test_maximum_steps_and_escaped_literals(self):
        self.steps = [dict(send="中" * 80, expect=value, reply=value, timeoutMs=3000)
                      for value in ["*" * 240, "你好" * 40, r".[]^$()\?+|{}*\E", " abc "] * 4]
        report, _ = self.run_plan()
        self.assertEqual([step["matchLine"] for step in report["steps"]], list(range(2, 18)))
        self.assertEqual(report["tx"]["bytes"], 241 * 16)
