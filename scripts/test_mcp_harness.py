"""Run from the checkout using python -B -m unittest discover -s scripts."""
import io
import json
import sys
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "examples"))
import mcp_harness as harness


class HarnessReport(unittest.TestCase):
    def invoke(self, out):
        stream = io.StringIO()
        argv = ["mcp_harness", "--wirepeek", str(out / "missing"), "--output", str(out)]
        with patch.object(sys, "argv", argv), redirect_stdout(stream):
            status = harness.main()
        return status, json.loads(stream.getvalue())

    def test_missing_server(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            status, report = self.invoke(out)
            self.assertNotEqual(status, 0)
            self.assertEqual(report["result"], "FAIL")
            self.assertEqual(report["stage"], "startup")
            self.assertEqual(report["error"], "FileNotFoundError")
            root = Path(report["artifacts"])
            self.assertEqual(root.parent, out.resolve())
            self.assertEqual(json.loads((root / "result.json").read_bytes()), report)
            _, second = self.invoke(out)
            self.assertNotEqual(second["artifacts"], str(root))

    def test_replay_failure_leaves_wire_data_intact(self):
        def fail(client, listener, root, progress):
            (root / "rx.raw").write_bytes(b"\xff\x00")
            progress["stage"] = "replay"
            raise RuntimeError("PRIVATE LOG")
        with tempfile.TemporaryDirectory() as tmp, patch.object(harness, "session"), patch.object(harness, "exercise", fail):
            status, report = self.invoke(Path(tmp))
            self.assertNotEqual(status, 0)
            self.assertEqual(report["stage"], "replay")
            root = Path(report["artifacts"])
            self.assertEqual((root / "rx.raw").read_bytes(), b"\xff\x00")
            self.assertEqual(json.loads((root / "result.json").read_bytes()), report)
            self.assertNotIn("PRIVATE LOG", json.dumps(report))

    def test_report_collision_keeps_existing_file(self):
        def exercise(client, listener, root, progress):
            (root / "result.json").write_bytes(b"preserve")
            return {"result":"PASS","artifacts":str(root)}
        with tempfile.TemporaryDirectory() as tmp, patch.object(harness, "session"), patch.object(harness, "exercise", exercise):
            status, report = self.invoke(Path(tmp))
            self.assertNotEqual(status, 0)
            self.assertEqual(report["result"], "FAIL")
            self.assertEqual(report["stage"], "report")
            self.assertEqual((Path(report["artifacts"]) / "result.json").read_bytes(), b"preserve")

    def test_invalid_output(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "ordinary"
            out.write_bytes(b"keep")
            status, report = self.invoke(out)
            self.assertEqual(status, 1)
            self.assertEqual(report["stage"], "output")
            self.assertIsNone(report["artifacts"])
            self.assertEqual(out.read_bytes(), b"keep")

    def test_shutdown_timeout_preserves_first_error(self):
        def fail(client, listener, root, progress):
            progress["stage"] = "replay"
            raise RuntimeError("private")

        with tempfile.TemporaryDirectory() as tmp, patch.object(harness.subprocess, "Popen") as start, \
                patch.object(harness, "Client"), patch.object(harness, "exercise", fail):
            proc = start.return_value.__enter__.return_value
            proc.wait.side_effect = [harness.subprocess.TimeoutExpired("hidden", 5), -1]
            status, report = self.invoke(Path(tmp))
            self.assertEqual(status, 1)
            self.assertEqual(report["stage"], "replay")
            self.assertEqual(report["error"], "RuntimeError")
            self.assertEqual(report["cleanupError"], "TimeoutExpired")
            proc.kill.assert_called_once()
