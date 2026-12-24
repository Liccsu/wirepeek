"""Run from the checkout using python -B -m unittest discover -s scripts."""
import hashlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
import zipfile
from contextlib import redirect_stdout
from pathlib import Path
from unittest.mock import Mock, patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "examples"))
import mcp_harness as harness


class HarnessReport(unittest.TestCase):
    def invoke(self, out, exe=sys.executable, archive=False):
        stream = io.StringIO()
        argv = ["mcp_harness", "--wirepeek", str(exe), "--output", str(out)]
        if archive:
            argv.append("--archive")
        with patch.object(sys, "argv", argv), redirect_stdout(stream):
            status = harness.main()
        return status, json.loads(stream.getvalue())

    def test_missing_server(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            status, report = self.invoke(out, out / "missing")
            self.assertNotEqual(status, 0)
            self.assertEqual(report["result"], "FAIL")
            self.assertEqual(report["stage"], "startup")
            self.assertEqual(report["error"], "FileNotFoundError")
            root = Path(report["artifacts"])
            self.assertEqual(root.parent, out.resolve())
            self.assertFalse((root / "evidence.zip").exists())
            self.assertEqual(json.loads((root / "result.json").read_bytes()), report)
            _, second = self.invoke(out, out / "missing")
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

    def test_executable_is_resolved_once_and_streamed(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(harness.subprocess, "Popen") as start, \
                patch.object(harness, "Client", side_effect=RuntimeError("hidden")):
            out = Path(tmp)
            exe = out / "wirepeek.exe"
            data = b"abc" * 500000
            exe.write_bytes(data)
            exe.chmod(0o700)
            with patch.dict(os.environ, {"PATH": tmp}):
                status, report = self.invoke(out, exe.name)
            self.assertEqual(status, 1)
            self.assertEqual(Path(start.call_args.args[0][0]), exe.resolve())
            self.assertEqual(report["executableSha256"], hashlib.sha256(data).hexdigest())
            self.assertNotIn("fixtureSha256", report)

    def test_replaced_input_is_not_launched(self):
        original = harness.executable_input

        def replace(name):
            saved = original(name)
            Path(name).write_bytes(b"different")
            return saved

        with tempfile.TemporaryDirectory() as tmp, patch.object(harness, "executable_input", replace), \
                patch.object(harness.subprocess, "Popen") as start, patch.object(harness, "Client"):
            out = Path(tmp)
            exe = out / "wirepeek.exe"
            exe.write_bytes(b"old")
            exe.chmod(0o700)
            status, report = self.invoke(out, exe)
            self.assertEqual(status, 1)
            start.assert_not_called()
            self.assertNotIn("executableSha256", report)

    def test_replacement_before_handshake(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(harness, "Client") as client:
            out = Path(tmp)
            exe = out / "wirepeek.exe"
            exe.write_bytes(b"old")
            exe.chmod(0o700)
            with patch.object(harness.subprocess, "Popen") as start:
                def replace(proc):
                    exe.write_bytes(b"different")
                    return proc
                start.return_value.__enter__.side_effect = lambda: replace(start.return_value)
                status, report = self.invoke(out, exe)
            client.assert_not_called()
            self.assertEqual(status, 1)
            self.assertEqual(report["stage"], "startup")
            self.assertNotIn("executableSha256", report)

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires packaged WirePeek")
    def test_embedded_example(self):
        exe, stamp, digest = harness.executable_input(os.environ["WIREPEEK_EXE"])
        command = [str(exe), "mcp", "--read-only", "--example"]
        with harness.session(command, {}, stamp, digest) as client:
            page = client.call("read_logs", limit=200, includeHex=True)
            capture, = client.call("list_captures")["captures"]
        raw = b"".join(bytes.fromhex(line["hex"]) for line in page["lines"])
        self.assertEqual(raw, Path(harness.__file__).with_name("uart-fault.txt").read_bytes())
        self.assertEqual((capture["rule"], capture["triggerId"]), ("HardFault", 121))
        self.assertTrue(capture["complete"])

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "set WIREPEEK_EXE to a local build")
    def test_loopback_fingerprints(self):
        exe = Path(os.environ["WIREPEEK_EXE"]).resolve(strict=True)
        script = Path(harness.__file__)
        fixture = script.with_name("uart-fault.txt")
        with tempfile.TemporaryDirectory() as tmp:
            result = subprocess.run([sys.executable, str(script), "--wirepeek", str(exe),
                                     "--output", tmp, "--archive"], capture_output=True, timeout=45, check=True)
            report = json.loads(result.stdout)
            root = Path(report["artifacts"])
            self.assertEqual(report, json.loads((root / "result.json").read_bytes()))
            self.assertEqual(report["sha256"], hashlib.sha256((root / "rx.raw").read_bytes()).hexdigest())
            self.assertEqual(report["fixtureSha256"], hashlib.sha256(fixture.read_bytes()).hexdigest())
            checksum = hashlib.sha256()
            with exe.open("rb") as f:
                for chunk in iter(lambda: f.read(1 << 20), b""):
                    checksum.update(chunk)
            self.assertEqual(report["executableSha256"], checksum.hexdigest())
            with zipfile.ZipFile(root / report["archive"]) as archive:
                info = json.loads(archive.read("manifest.json"))
                self.assertEqual(info["run"]["result"], "PASS")
                for name, key in [("rx.raw", "sha256"), ("fault.json", "snapshotSha256")]:
                    self.assertEqual(archive.read(name), (root / name).read_bytes())
                    self.assertEqual(info["files"][name]["sha256"], report[key])

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires WirePeek build")
    def test_replay_excludes_later_live_faults(self):
        import verify_evidence

        original = harness.Client.call
        # Two faults in one recording. Without the last line, only the
        # second fault is truncated. The first replay window is complete.
        trace = b"boot\n"*100 + b"HardFault PC=0x08001234\nHardFault\n" + b"x\n"*29
        for extra, quiet in ((True, False), (False, False), (True, True)):
            with self.subTest(extra=extra, quiet=quiet), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                (root / "uart-fault.txt").write_bytes(trace + (b"x\n" if extra else b""))
                observed = {}

                def call(client, name, /, **args):
                    if name == "open_log":
                        observed["before"] = original(client, "list_captures")["lastId"]
                        if quiet:
                            # Substitute a quiet import, leaving the original RX intact.
                            folder, = (p for p in root.iterdir() if p.is_dir())
                            (folder / "quiet.raw").write_bytes(b"quiet\n")
                            args["name"] = "quiet.raw"
                    if name == "wait_for_capture" and "before" in observed:
                        observed["after"] = args["afterId"]
                        if quiet:
                            args["timeoutMs"] = 500
                        reply = original(client, name, **args)
                        observed["id"] = reply["id"]
                        return reply
                    return original(client, name, **args)

                with patch.object(harness, "__file__", str(root / "mcp_harness.py")), \
                        patch.object(harness.Client, "call", call):
                    status, report = self.invoke(root, os.environ["WIREPEEK_EXE"], archive=True)
                self.assertEqual(status, 1 if quiet else 0, report)
                self.assertEqual(observed["before"], 2)
                self.assertEqual(observed["after"], 2)
                if quiet:
                    self.assertEqual(report["stage"], "replay")
                    self.assertNotIn("id", observed)
                else:
                    self.assertEqual(observed["id"], 3)
                folder = Path(report["artifacts"])
                archive = folder / report["archive"]
                verified = verify_evidence.verify(archive.read_bytes())
                self.assertEqual(verified["result"], "FAIL" if quiet else "PASS")
                with zipfile.ZipFile(archive) as z:
                    for member in ("rx.raw", "fault.json"):
                        self.assertEqual(z.read(member), (folder / member).read_bytes())

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires WirePeek build")
    def test_capture_pages_loopback(self):
        import verify_evidence

        original = harness.Client.call
        for broken in (False, True):
            with self.subTest(broken=broken), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                # More than 128 KiB of text + HEX, even before the trigger.
                trace = b"".join(bytes([0xff])*1024 + str(i).encode() + b"\n" for i in range(100))
                trace += b"HardFault PC=0x08001234\n" + b"after\r\n"*30
                (root / "uart-fault.txt").write_bytes(trace)
                offsets = []

                def call(client, name, /, **args):
                    reply = original(client, name, **args)
                    if name == "get_capture":
                        offsets.append(args.get("offset", 0))
                        if broken and len(offsets) == 2:
                            reply["nextOffset"] = offsets[-1]
                    return reply

                with patch.object(harness, "__file__", str(root / "mcp_harness.py")), \
                        patch.object(harness.Client, "call", call):
                    status, report = self.invoke(root, os.environ["WIREPEEK_EXE"], archive=True)
                self.assertEqual(status, int(broken), report)
                self.assertGreaterEqual(len(offsets), 2)
                folder = Path(report["artifacts"])
                verified = verify_evidence.verify((folder / report["archive"]).read_bytes())
                self.assertEqual(verified["result"], "FAIL" if broken else "PASS")
                self.assertTrue((folder / "rx.raw").read_bytes().endswith(trace))
                if broken:
                    self.assertEqual(report["stage"], "verify_capture")
                    self.assertEqual(len(offsets), 2)
                    self.assertFalse((folder / "fault.json").exists())
                else:
                    snapshot = json.loads((folder / "fault.json").read_bytes())
                    self.assertEqual(len(snapshot["lines"]), 131)
                    self.assertEqual(b"".join(bytes.fromhex(l["hex"]) for l in snapshot["lines"]), trace)

    def test_capture_pages_checks_boundaries(self):
        fault = {"id": 1, "triggerId": 101}
        lines = [{"id": i, "hex": "0a", "text": "", "continued": False} for i in range(1, 132)]

        def page(start, end):
            capture = dict(fault, metadata={"channel": 1}, lines=lines[start:end])
            return dict(capture=capture, total=131, nextOffset=end, more=end < 131)

        call = Mock(side_effect=[page(0, 1), page(1, 100), page(100, 131)])
        self.assertEqual(harness.capture_window(call, fault), page(0, 131)["capture"])
        self.assertEqual([args.kwargs["offset"] for args in call.call_args_list], [0, 1, 100])
        for invalid in (page(0, 0), dict(page(0, 1), total=131.0), dict(page(0, 1), total=130),
                        dict(page(0, 1), capture=list(fault.items())), dict(page(0, 1), more=1), dict(page(0, 1), more=False),
                        dict(page(0, 1), nextOffset=True), dict(page(0, 1), nextOffset=0),
                        dict(page(0, 1), nextOffset=2), dict(page(0, 131), more=True)):
            with self.subTest(keys=invalid.keys()), self.assertRaises(RuntimeError):
                harness.capture_window(Mock(return_value=invalid), fault)
        for change in (dict(id=2), dict(id=True), dict(triggerId=102), dict(triggerId=101.0),
                       dict(metadata={"channel": True}), dict(lines=lines), dict(lines=lines[:1])):
            last = page(130, 131)
            last["capture"].update(change)
            with self.subTest(key=list(change)), self.assertRaises(RuntimeError):
                harness.capture_window(Mock(side_effect=[page(0, 130), last]), fault)
        for change in (dict(id=131.0), dict(id=130), dict(hex="0"), dict(hex="0a "),
                       dict(hex="0a"*4097), dict(hex=None), dict(hex="GG"),
                       dict(text="x"*4097), dict(text=None), dict(other=[1]), dict(continued=0)):
            last = page(130, 131)
            last["capture"]["lines"] = [dict(lines[-1], **change)]
            with self.subTest(key=list(change)), self.assertRaises(RuntimeError):
                harness.capture_window(Mock(side_effect=[page(0, 130), last]), fault)
        with patch.dict(harness.LIMITS, {"fault.json": 5000}), self.assertRaises(RuntimeError):
            harness.capture_window(Mock(side_effect=[page(0, 65), page(65, 131)]), fault)

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires WirePeek build")
    def test_replay_content_preserves_original_evidence(self):
        import verify_evidence

        original = harness.Client.call
        trace = b"\xff"*1024 + b"\r\n"
        trace = trace*100 + b"HardFault PC=0x08001234\n" + b"after\n"*30
        for change in ("pc", "byte", "text", "continued", "gap"):
            with self.subTest(change=change), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                (root / "uart-fault.txt").write_bytes(trace)
                pages = []

                def call(client, name, /, **args):
                    if name == "open_log" and change == "pc":
                        folder, = (p for p in root.iterdir() if p.is_dir())
                        raw = (folder / "rx.raw").read_bytes()
                        (folder / "other.raw").write_bytes(raw.replace(b"08001234", b"0800ffff"))
                        args["name"] = "other.raw"
                    reply = original(client, name, **args)
                    if name == "get_capture" and args["id"] == 2:
                        pages.append(args["offset"])
                        if change == "pc":
                            # Keep the expected file label so only the bytes expose the change.
                            reply["capture"]["metadata"]["endpoint"] = "rx.raw"
                        if not reply["more"]:
                            last = reply["capture"]["lines"][-1]
                            if change == "byte":
                                last["hex"] = "00" + last["hex"][2:]
                            elif change == "text":
                                last["text"] = "PRIVATE"
                            elif change == "continued":
                                last["continued"] = True
                            elif change == "gap":
                                last["gap"] = 1
                    return reply

                with patch.object(harness, "__file__", str(root / "mcp_harness.py")), \
                        patch.object(harness.Client, "call", call):
                    status, report = self.invoke(root, os.environ["WIREPEEK_EXE"], archive=True)
                self.assertEqual(status, 1, report)
                self.assertEqual(report["stage"], "replay")
                self.assertGreater(len(pages), 1)
                self.assertNotIn("PRIVATE", json.dumps(report))
                folder = Path(report["artifacts"])
                archive = folder / report["archive"]
                self.assertEqual(verify_evidence.verify(archive.read_bytes())["result"], "FAIL")
                with zipfile.ZipFile(archive) as z:
                    self.assertTrue(z.read("rx.raw").endswith(trace))
                    self.assertEqual(z.read("fault.json"), (folder / "fault.json").read_bytes())
                    self.assertNotIn("other.raw", z.namelist())

    def test_replay_content_relative_positions(self):
        def window(start, capture_id, clock):
            rows = [dict(id=start+i, hex="aa0a", text="�", continued=False, time=clock)
                    for i in range(1, 132)]
            rows[100]["trigger"] = capture_id
            rows[101]["trigger"] = capture_id + 1
            return dict(id=capture_id, rule="HardFault", triggerId=start+101, before=100, after=30,
                        complete=True, triggeredAt=clock, lines=rows,
                        metadata=dict(transport="file", endpoint="rx.raw"))

        live = window(10, 3, "12:00:00.000")
        live["metadata"] = {"transport": "tcp-client"}
        replay = window(141, 8, "")
        replay["lines"][0]["hex"] = "AA0A"
        harness.check_replay_content(live, replay, 10, 141)
        with self.assertRaises(RuntimeError):
            harness.check_replay_content(live, window(142, 8, ""), 10, 141)
        for change in (dict(trigger=0), dict(trigger=10), dict(trigger=True), dict(gap=False),
                       dict(session="reset"), dict(time="12:00:00.000")):
            bad = window(141, 8, "")
            bad["lines"][101].update(change)
            with self.subTest(change=change), self.assertRaises(RuntimeError):
                harness.check_replay_content(live, bad, 10, 141)
        # Old engines omitted later trigger markers in both windows.
        for capture in (live, replay):
            del capture["lines"][101]["trigger"]
        harness.check_replay_content(live, replay, 10, 141)

    def test_replay_cursor_checks_order_and_ids(self):
        index = {"lastId": 4, "cursor": {"line": 155}, "captures": [{"id": 4}, {"id": 2}]}
        replay = {"rule": "HardFault", "id": 5, "triggerId": 280, "at": "",
                  "complete": True, "before": 100, "after": 30}
        call = Mock(side_effect=[{}, index, {}, replay])
        harness.replay_capture(call, 1)
        self.assertEqual(call.call_args_list, [
            unittest.mock.call("clear_logs"),
            unittest.mock.call("list_captures"),
            unittest.mock.call("open_log", name="rx.raw"),
            unittest.mock.call("wait_for_capture", afterId=4, requireComplete=True),
        ])
        for bad in (True, None, "4", 4.0, -1, 0, 1, 3, 5, 2**53):
            with self.subTest(last=bad), self.assertRaises(RuntimeError):
                harness.replay_capture(Mock(side_effect=[{}, dict(index, lastId=bad)]), 2)
        for ids in ([], [1], [1, 5], [4, True], [4.0], [4, -1], [4, None]):
            with self.subTest(ids=ids), self.assertRaises(RuntimeError):
                bad = dict(index, captures=[{"id": i} for i in ids])
                harness.replay_capture(Mock(side_effect=[{}, bad]), 1)
        for live in (True, 1.0, 0, 5):
            with self.subTest(live=live), self.assertRaises(RuntimeError):
                harness.replay_capture(Mock(side_effect=[{}, index]), live)
        for bad in (True, None, "5", 5.0, 1, 4, 2**53):
            with self.subTest(replay=bad), self.assertRaises(RuntimeError):
                harness.replay_capture(Mock(side_effect=[{}, index, {}, dict(replay, id=bad)]), 1)

        for change in (dict(rule="Watchdog"), dict(complete=False), dict(complete=1),
                       dict(before=99), dict(before=100.0), dict(after=29), dict(after=30.0),
                       dict(reason="interrupted"), dict(timed=True), dict(at="12:34:56"),
                       dict(triggerId=155), dict(triggerId=280.0), dict(triggerId=2**53)):
            with self.subTest(change=change), self.assertRaises(RuntimeError):
                harness.replay_capture(Mock(side_effect=[{}, index, {}, dict(replay, **change)]), 1)

    def test_failure_archive_uses_only_expected_files(self):
        def fail(client, listener, root, progress):
            (root / "rx.raw").write_bytes(b"\xff\x00")
            (root / "rx.raw.wpidx").write_bytes(b"index")
            (root / "private.txt").write_bytes(b"do not include")
            progress["stage"] = "capture"
            raise RuntimeError("PRIVATE LOG")
        with tempfile.TemporaryDirectory() as tmp, patch.object(harness, "session"), patch.object(harness, "exercise", fail):
            status, report = self.invoke(Path(tmp), archive=True)
            self.assertEqual(status, 1)
            self.assertEqual(report["stage"], "capture")
            root = Path(report["artifacts"])
            self.assertEqual(report["archive"], "evidence.zip")
            self.assertEqual(report, json.loads((root / "result.json").read_bytes()))
            with zipfile.ZipFile(root / report["archive"]) as archive:
                self.assertCountEqual(archive.namelist(), ["manifest.json", "rx.raw", "rx.raw.wpidx"])
                info = json.loads(archive.read("manifest.json"))
                self.assertEqual(info["schema"], "wirepeek.loopback.v1")
                self.assertEqual(info["run"]["result"], "FAIL")
                self.assertNotIn("artifacts", info["run"])
                self.assertNotIn("PRIVATE LOG", str(info))
                for name in ["rx.raw", "rx.raw.wpidx"]:
                    data = (root / name).read_bytes()
                    self.assertEqual(archive.read(name), data)
                    self.assertEqual(info["files"][name], {"size": len(data), "sha256": hashlib.sha256(data).hexdigest()})

    def test_unsafe_or_changed_inputs_never_archived(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            secret = out / "secret"
            secret.write_bytes(b"private")
            for kind in ["directory", "link", "large", "changed", "collision"]:
                def exercise(client, listener, root, progress):
                    raw = root / "rx.raw"
                    if kind == "directory":
                        raw.mkdir()
                    elif kind == "link":
                        os.link(secret, raw)
                    elif kind == "large":
                        with raw.open("xb") as f:
                            f.truncate(3 << 20)
                    elif kind == "collision":
                        (root / "evidence.zip").write_bytes(b"keep")
                        progress["stage"] = "replay"
                        raise RuntimeError("primary")
                    else:
                        raw.write_bytes(b"tampered")
                    return {"result": "PASS", "artifacts": str(root), "sha256": "0"*64, "rx": 8}
                with self.subTest(kind=kind), patch.object(harness, "session"), patch.object(harness, "exercise", exercise):
                    status, report = self.invoke(out, archive=True)
                    self.assertEqual(status, 1)
                    self.assertIn("archiveError", report)
                    self.assertNotIn("archive", report)
                    path = Path(report["artifacts"]) / "evidence.zip"
                    if kind == "collision":
                        self.assertEqual(report["stage"], "replay")
                        self.assertEqual(report["error"], "RuntimeError")
                        self.assertEqual(path.read_bytes(), b"keep")
                    else:
                        self.assertEqual(report["stage"], "archive")
                        self.assertFalse(path.exists())

    def test_late_failure_cannot_silently_drop_verified_evidence(self):
        for name in ["rx.raw", "fault.json"]:
            with self.subTest(name=name), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                result = {"result": "FAIL", "stage": "replay"}
                if name == "rx.raw":
                    result.update(sha256="0" * 64, rx=12)
                else:
                    result.update(snapshotSha256="0" * 64)
                with self.assertRaises(FileNotFoundError):
                    harness.archive_run(root, result)
                self.assertFalse((root / "evidence.zip").exists())

    def test_replay_error_survives_changed_raw(self):
        def fail(client, listener, root, progress):
            progress.update(stage="replay", rx=3, sha256=hashlib.sha256(b"old").hexdigest())
            (root / "rx.raw").write_bytes(b"new")
            raise TimeoutError("private")
        with tempfile.TemporaryDirectory() as tmp, patch.object(harness, "session"), patch.object(harness, "exercise", fail):
            status, report = self.invoke(Path(tmp), archive=True)
            self.assertEqual(status, 1)
            self.assertEqual(report["error"], "TimeoutError")
            self.assertEqual(report["stage"], "replay")
            self.assertEqual(report["archiveError"], "RuntimeError")
            self.assertFalse((Path(report["artifacts"]) / "evidence.zip").exists())

    def test_reject_unsafe_raw_before_digest_comparison(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            raw = root / "rx.raw"
            with raw.open("xb") as f:
                f.truncate((2 << 20) + 1)
            with self.assertRaises(RuntimeError):
                harness.read_evidence(root, raw.name)
            raw.unlink()
            other = root / "not-raw"
            other.write_bytes(b"other")
            os.link(other, raw)
            with self.assertRaises(RuntimeError):
                harness.read_evidence(root, raw.name)
            raw.unlink()
            if os.name == "posix":
                raw.symlink_to(other)
                with self.assertRaises(RuntimeError):
                    harness.read_evidence(root, raw.name)
                raw.unlink()
                os.mkfifo(raw)
                with self.assertRaises(RuntimeError):
                    harness.read_evidence(root, raw.name)

    def test_windows_path_and_descriptor_clocks(self):
        from types import SimpleNamespace

        # A Windows path stat may copy birthtime into ctime, while fstat
        # keeps change time. Both share the same explicit creation time.
        path = dict(st_mode=0o100644, st_dev=2, st_ino=7, st_size=4096,
                    st_mtime_ns=120, st_birthtime_ns=100, st_ctime_ns=100)
        fd = dict(path, st_ctime_ns=150)
        with patch.object(os, "name", "nt"):
            expected = harness.file_stamp(SimpleNamespace(**path))
            self.assertEqual(expected, harness.file_stamp(SimpleNamespace(**fd)))
            for field in ("st_dev", "st_ino", "st_size", "st_mtime_ns", "st_birthtime_ns"):
                changed = {**fd, field: fd[field] + 1}
                self.assertNotEqual(expected, harness.file_stamp(SimpleNamespace(**changed)))
            older = path.copy()
            del older["st_birthtime_ns"]
            self.assertEqual(expected, harness.file_stamp(SimpleNamespace(**older)))
        with patch.object(os, "name", "posix"):
            self.assertNotEqual(harness.file_stamp(SimpleNamespace(**path)),
                                harness.file_stamp(SimpleNamespace(**fd)))

    def test_recheck_links_on_open_handle_and_final_path(self):
        from types import SimpleNamespace

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            raw = root / "rx.raw"
            raw.write_bytes(b"same")
            before = raw.lstat()
            attrs = {k: getattr(before, k) for k in dir(before) if k.startswith("st_")}
            after = SimpleNamespace(**dict(attrs, st_nlink=2))
            with patch.object(harness.os, "fstat", side_effect=[before, after]):
                with self.assertRaises(RuntimeError):
                    harness.read_evidence(root, raw.name)
            with patch.object(Path, "lstat", side_effect=[before, after]):
                with self.assertRaises(RuntimeError):
                    harness.read_evidence(root, raw.name)
