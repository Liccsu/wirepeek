"""Verify only explicitly supplied plan evidence, including real MCP output."""
import copy
import hashlib
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
import warnings
import zipfile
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
        paths = paths or self.paths
        before = {p: p.read_bytes() for p in paths if p.is_file()}
        proc = subprocess.run([sys.executable, "-B", SCRIPT, *paths],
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

    def run_plan(self, plan, success=False):
        plan.write_bytes(self.plan.read_bytes())
        proc = subprocess.run([sys.executable, "-B", SCRIPT.with_name("mcp_plan.py"), plan,
                               "--execute", "--wirepeek", os.environ["WIREPEEK_EXE"],
                               "--output", plan.parent], capture_output=True, timeout=30)
        self.assertEqual(proc.returncode, 0 if success else 1, proc.stderr)
        self.assertEqual(proc.stderr, b"")
        report = json.loads(proc.stdout)
        root = Path(report["artifacts"])
        self.assertEqual(root.parent, plan.parent.resolve())
        paths = [plan, root / "result.json", root / "tx.raw", root / "rx.raw"]
        self.assertEqual(json.loads(paths[1].read_bytes()), report)
        self.assertEqual(self.cli(0, paths)["result"], "PASS" if success else "FAIL")
        return paths

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires packaged WirePeek")
    def test_real_plan_reports(self):
        from archive_plan import collect

        self.steps[1].update(late=False, reply="READY", timeoutMs=3000)
        self.save_plan()
        paths = self.run_plan(self.plan.with_name("success.json"), success=True)
        with self.assertRaises(ValueError):
            collect(*paths)

    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires packaged WirePeek")
    def test_compare_plan_archives_real(self):
        materials = self.plan.parent / "PRIVATE"
        materials.mkdir()
        # Two independent timeouts on the same plan; the third run changes
        # only when the identical mismatching reply reaches the client.
        runs = [self.run_plan(materials / name) for name in ("late1.json", "late2.json")]
        self.steps[1]["late"] = False
        self.save_plan()
        runs.append(self.run_plan(materials / "mismatch.json"))
        self.assertEqual(len({result.parent for _, result, _, _ in runs}), 3)
        before = {p: p.read_bytes() for run in runs for p in run}
        digest = hashlib.sha256()
        with open(shutil.which(os.environ["WIREPEEK_EXE"]), "rb") as exe:
            for chunk in iter(lambda: exe.read(1 << 20), b""):
                digest.update(chunk)
        packages = self.plan.parent / "archives"
        packages.mkdir()
        archives = []
        for (plan, report, tx, rx), line in zip(runs, ("lateLine", "lateLine", "observedLine")):
            result = json.loads(before[report])
            self.assertEqual(result["executableSha256"], digest.hexdigest())
            self.assertEqual([s["result"] for s in result["steps"]], ["PASS", "WAIT_TIMEOUT"])
            self.assertEqual(result["steps"][1][line], 3)
            self.assertEqual(tx.read_bytes(), self.tx.read_bytes())
            self.assertEqual(rx.read_bytes(), self.rx.read_bytes())
            archive = packages / (plan.stem + ".zip")
            proc = subprocess.run([sys.executable, "-B", SCRIPT.with_name("archive_plan.py"),
                                   plan, report, archive, "--tx", tx, "--rx", rx],
                                  capture_output=True, timeout=10)
            self.assertEqual(proc.returncode, 0)
            self.assertEqual(proc.stderr, b"")
            self.assertEqual(json.loads(proc.stdout), {"outcome": "consistent"})
            archives.append(archive)

        expected = [dict(outcome="both_failed", firstChangedStep=None, sameExecutable=True,
                         stages=["exchange", "exchange"]), dict(outcome="different_plan")]
        for candidate, outcome in zip(runs[1:], expected):
            proc = subprocess.run([sys.executable, "-B", SCRIPT.with_name("compare_plans.py"),
                                   *runs[0], *candidate], capture_output=True, timeout=10)
            self.assertEqual(proc.returncode, 1)
            self.assertEqual(proc.stderr, b"")
            self.assertEqual(json.loads(proc.stdout), outcome)

        for path, data in before.items():
            self.assertEqual(path.read_bytes(), data)
        # No original paths available to the archive reader.
        materials.rename(materials.with_name("moved"))
        originals = {path: path.read_bytes() for path in archives}
        for archive in archives:
            self.check_archive(archive, 0)
        for candidate, outcome in zip(archives[1:], expected):
            self.check_archive_pair(archives[0], candidate, outcome)
        self.assertEqual(set(packages.iterdir()), set(originals))
        for path, data in originals.items():
            self.assertEqual(path.read_bytes(), data)

    def test_compare_verified_runs(self):
        from compare_plans import compare

        other = self.result.with_name("other.json")

        def candidate(report):
            other.write_bytes(json.dumps(report).encode())
            return [self.plan, other, self.tx, self.rx]

        right = candidate({**self.report, "executableSha256": "a" * 64})
        out = compare(self.paths, right)
        self.assertEqual(out["outcome"], "both_failed")
        self.assertFalse(out["sameExecutable"])
        self.assertIsNone(out["firstChangedStep"])
        plan = self.plan.with_name("other-plan.json")
        plan.write_bytes(self.plan.read_bytes() + b" ")
        other_paths = candidate({**self.report, "planSha256": sha(plan.read_bytes())})
        other_paths[0] = plan
        self.assertEqual(compare(self.paths, other_paths), {"outcome": "different_plan"})
        self.tx.unlink()
        self.assertEqual(compare(self.paths, other_paths), {"outcome": "insufficient"})
        other.write_bytes(b"{}")
        with self.assertRaises(ValueError):
            compare(self.paths, other_paths)

    def test_compare_first_timeout(self):
        from compare_plans import compare

        self.steps = self.steps[:1]
        self.save_plan()
        self.tx.write_bytes(b"status\n")
        self.rx.write_bytes(b"READY\nREADY\n")
        r = self.report
        r.update(count=1, steps=r["steps"][:1], planSha256=sha(self.plan.read_bytes()),
                 tx=summary(self.tx.read_bytes()), rx=summary(self.rx.read_bytes()))
        r.pop("stage")
        r.update(result="PASS")
        self.write(r)
        self.assertEqual(compare(self.paths, self.paths)["outcome"], "same_observations")
        other = self.result.with_name("timeout.json")
        row = r["steps"][0]
        row.pop("matchLine")
        row.update(result="WAIT_TIMEOUT", observedLine=2)
        r.update(result="FAIL", stage="exchange")
        other.write_bytes(json.dumps(r).encode())
        right = [self.plan, other, self.tx, self.rx]
        out = compare(self.paths, right)
        self.assertEqual((out["outcome"], out["firstChangedStep"]), ("pass_to_fail", 1))
        self.assertEqual(out["stages"], [None, "exchange"])
        self.assertEqual(compare(right, self.paths)["outcome"], "fail_to_pass")

        def invoke(code, outcome):
            proc = subprocess.run([sys.executable, "-B", SCRIPT.with_name("compare_plans.py"),
                                   *self.paths, *right], capture_output=True, timeout=10)
            self.assertEqual(proc.returncode, code)
            self.assertEqual(proc.stderr, b"")
            self.assertNotIn(b"PRIVATE", proc.stdout)
            self.assertEqual(json.loads(proc.stdout)["outcome"], outcome)

        invoke(1, "pass_to_fail")
        passed = json.loads(self.result.read_bytes())
        passed["executableSha256"] = "0" * 64
        other.write_bytes(json.dumps(passed).encode())
        invoke(0, "same_observations")
        passed.update(result="FAIL", stage="shutdown", error="RuntimeError")
        other.write_bytes(json.dumps(passed).encode())
        out = compare(self.paths, right)
        self.assertFalse(out["sameExecutable"])
        self.assertIsNone(out["firstChangedStep"])
        self.assertEqual(out["stages"], [None, "shutdown"])
        other.write_bytes(b"{}")
        invoke(2, "invalid_evidence")

        # Keep the first exchange identical and change only the second.
        self.steps.append(dict(send="status", expect="READY", reply="READY", timeoutMs=150))
        self.save_plan()
        self.tx.write_bytes(b"status\nstatus\n")
        self.rx.write_bytes(b"READY\nREADY\nREADY\n")
        pair = json.loads(self.result.read_bytes())
        pair.update(count=2, planSha256=sha(self.plan.read_bytes()),
                    tx=summary(self.tx.read_bytes()), rx=summary(self.rx.read_bytes()))
        second = dict(step=2, result="PASS", beforeLine=2, timeoutMs=150, sentBytes=7, matchLine=3)
        pair["steps"].append(second)
        self.write(pair)
        second.pop("matchLine")
        second.update(result="WAIT_TIMEOUT", observedLine=3)
        pair.update(result="FAIL", stage="exchange")
        other.write_bytes(json.dumps(pair).encode())
        self.assertEqual(compare(self.paths, right)["firstChangedStep"], 2)

    def archive(self, code, *streams):
        output = self.plan.with_name("failure.zip")
        proc = subprocess.run([sys.executable, "-B", SCRIPT.with_name("archive_plan.py"),
                               self.plan, self.result, output, *streams], capture_output=True, timeout=10)
        self.assertEqual(proc.returncode, code, (proc.stdout, proc.stderr))
        self.assertEqual(proc.stderr, b"")
        self.assertEqual(json.loads(proc.stdout), {"outcome": [
            "consistent", "insufficient", "invalid_evidence", "archive_error"][code]})
        if code == 2:
            self.assertFalse(output.exists())
        if code >= 2:
            return
        if os.name != "nt":
            self.assertEqual(output.stat().st_mode & 0o077, 0)
        self.check_archive(output, code)
        with zipfile.ZipFile(output) as archive:
            files = {name: archive.read(name) for name in archive.namelist()}
        output.unlink()
        self.assertNotIn(b"PRIVATE", b"".join(files.values()))
        manifest = json.loads(files.pop("manifest.json"))
        self.assertEqual(manifest["schema"], "wirepeek.plan-archive.v1")
        self.assertEqual(manifest["outcome"], "insufficient" if code else "consistent")
        self.assertEqual(manifest["files"], {k: summary(v) for k, v in files.items()})
        self.assertEqual(files.pop("plan.json"), self.plan.read_bytes())
        self.assertEqual(json.loads(files.pop("result.json")), {**self.report, "artifacts": ""})
        return files

    def test_archive_timeout_and_missing(self):
        original = self.result.read_bytes()
        self.assertEqual(self.archive(0, "--tx", self.tx, "--rx", self.rx),
                         {"tx.raw": self.tx.read_bytes(), "rx.raw": self.rx.read_bytes()})
        self.assertEqual(self.result.read_bytes(), original)
        self.tx.unlink()
        self.assertEqual(self.archive(1, "--tx", self.tx, "--rx", self.rx), {"rx.raw": self.rx.read_bytes()})
        self.rx.write_bytes(b"extra")
        self.archive(2, "--tx", self.tx, "--rx", self.rx)
        self.report["rx"] = summary(b"extra")
        self.write(self.report)
        self.archive(2, "--rx", self.rx)

    def test_archive_partial_extra_write_and_empty_recording(self):
        self.tx.write_bytes(self.tx.read_bytes() + b"extra\x00\xff")
        self.rx.write_bytes(b"")
        self.report.pop("tx")
        self.report.pop("rx")
        self.report.update(stage="disconnect", peerEOF=False, error="RuntimeError", evidenceComplete=False,
                           partial=dict(tx=summary(self.tx.read_bytes()), rx=summary(b"")))
        self.write(self.report)
        self.assertEqual(self.archive(1, "--tx", self.tx, "--rx", self.rx),
                         {"tx.raw": self.tx.read_bytes(), "rx.raw": b""})
        self.assertEqual(self.archive(1), {})
        self.tx.unlink()
        self.rx.write_bytes(b"wrong")
        self.archive(2, "--tx", self.tx, "--rx", self.rx)
        del self.report["partial"]["rx"]
        self.write(self.report)
        self.archive(2, "--rx", self.rx)

    def test_archive_refuses_overwrite_and_unsafe_files(self):
        output = self.plan.with_name("failure.zip")
        output.write_bytes(b"old")
        self.archive(3, "--tx", self.tx, "--rx", self.rx)
        self.assertEqual(output.read_bytes(), b"old")
        output.unlink()
        self.archive(2, "--tx", self.tx.parent)
        if os.name != "nt":
            alias = self.tx.with_name("alias")
            os.link(self.tx, alias)
            self.archive(2, "--tx", self.tx)
            alias.unlink()
            alias.symlink_to(self.tx)
            self.archive(2, "--tx", alias)
            alias.unlink()
            os.mkfifo(alias)
            self.archive(2, "--tx", alias)
        self.tx.write_bytes(b"x" * 8193)
        self.archive(2, "--tx", self.tx)

    def test_archive_only_explicit_inputs_once(self):
        from archive_plan import collect

        self.report["artifacts"] = str(self.result.parent / "PRIVATE")
        self.write(self.report)
        with patch("builtins.open", wraps=open) as reader, patch("subprocess.Popen") as start, \
                patch("socket.socket") as socket:
            outcome, files = collect(self.plan, self.result, rx=self.rx)
        self.assertEqual(outcome, "insufficient")
        self.assertNotIn("tx.raw", files)
        self.assertEqual([Path(call.args[0]) for call in reader.call_args_list], [self.plan, self.result, self.rx])
        start.assert_not_called()
        socket.assert_not_called()

    def test_archive_write_failure_and_conflicting_paths(self):
        from archive_plan import publish

        output = self.plan.with_name("failure.zip")
        before = set(output.parent.iterdir())
        with patch("zipfile.ZipFile.writestr", side_effect=OSError), self.assertRaises(OSError):
            publish(output, {"manifest.json": b"{}"})
        self.assertEqual(set(output.parent.iterdir()), before)
        self.archive(2, "--tx", output)
        self.archive(2, "--rx", output.with_name("FAILURE.ZIP"))
        target = output.with_name("é.zip")
        alias = output.with_name("E\u0301.zip")
        if os.name != "nt":
            link = output.with_name("via-link")
            link.symlink_to(output.parent, target_is_directory=True)
            alias = link / alias.name
        proc = subprocess.run([sys.executable, "-B", SCRIPT.with_name("archive_plan.py"),
                               self.plan, self.result, target, "--tx", alias], capture_output=True, timeout=10)
        self.assertEqual(proc.returncode, 2)
        self.assertFalse(target.exists())
        self.result.write_bytes(b'{"schema":"x","schema":"y"}')
        self.archive(2)

    def check_archive(self, path, code):
        before = path.read_bytes()
        proc = subprocess.run([sys.executable, "-B", SCRIPT.with_name("verify_plan_archive.py"), path],
                              capture_output=True, timeout=10)
        self.assertEqual(proc.returncode, code, (proc.stdout, proc.stderr))
        self.assertEqual(proc.stderr, b"")
        expected = [{"outcome": "consistent", "result": "FAIL"},
                    {"outcome": "insufficient"}, {"outcome": "invalid_evidence"}]
        self.assertEqual(json.loads(proc.stdout), expected[code])
        self.assertEqual(path.read_bytes(), before)

    def test_archive_reader_checks_present_bytes_even_when_missing_or_rehashed(self):
        from archive_plan import collect
        from verify_plan_archive import verify

        _, files = collect(*self.paths)
        files.pop("manifest.json")

        def package(payload, outcome="consistent"):
            manifest = dict(schema="wirepeek.plan-archive.v1", outcome=outcome,
                            files={k: summary(v) for k, v in payload.items()})
            return self.pack({**payload, "manifest.json": json.dumps(manifest).encode()})

        for key, other in (("tx", "rx"), ("rx", "tx")):
            changed = {**files, key + ".raw": b"PRIVATE"}
            with self.assertRaises(ValueError):
                verify(package(changed))
            del changed[other + ".raw"]
            with self.assertRaises(ValueError):
                verify(package(changed, "insufficient"))
            report = json.loads(files["result.json"])
            report[key] = summary(b"PRIVATE")
            changed["result.json"] = json.dumps(report).encode()
            with self.assertRaises(ValueError):
                verify(package(changed, "insufficient"))
        for wrong in ({"artifacts": "../PRIVATE"}, {"result": "PASS"}, {"count": 4}):
            report = {**json.loads(files["result.json"]), **wrong}
            with self.assertRaises(ValueError):
                verify(package({**files, "result.json": json.dumps(report).encode()}))
        with self.assertRaises(ValueError):
            verify(package({**files, "plan.json": files["plan.json"] + b" "}))
        with self.assertRaises(ValueError):
            verify(package(files, "insufficient"))
        self.report.update(evidenceComplete=False, peerEOF=False, stage="disconnect", error="OSError",
                           partial=dict(tx=self.report.pop("tx"), rx=self.report.pop("rx")))
        self.write(self.report)
        _, partial = collect(*self.paths)
        partial.pop("manifest.json")
        with self.assertRaises(ValueError):
            verify(package(partial))
        partial.pop("tx.raw")
        partial["rx.raw"] = b"PRIVATE"
        with self.assertRaises(ValueError):
            verify(package(partial, "insufficient"))

    @staticmethod
    def pack(files, compression=zipfile.ZIP_STORED):
        output = io.BytesIO()
        with zipfile.ZipFile(output, "w", compression=compression) as archive:
            for name, raw in files.items():
                archive.writestr(name, raw)
        return output.getvalue()

    def test_archive_reader_bounds_and_manifest(self):
        from archive_plan import collect
        from verify_plan_archive import verify
        import verify_evidence

        _, files = collect(*self.paths)
        good = self.pack(files)
        self.assertEqual(verify(good), "consistent")
        with self.assertRaises(ValueError):
            verify_evidence.verify(good)
        raw = files["manifest.json"]
        for edit in (lambda m: m.update(schema="wirepeek.loopback.v1"),
                     lambda m: m.update(extra=True), lambda m: m["files"].pop("tx.raw"),
                     lambda m: m["files"]["tx.raw"].update(sha256="a" * 64),
                     lambda m: m["files"]["tx.raw"].update(bytes=float(len(files["tx.raw"])))):
            manifest = json.loads(raw)
            edit(manifest)
            with self.assertRaises(ValueError):
                verify(self.pack({**files, "manifest.json": json.dumps(manifest).encode()}))
        _, without_streams = collect(self.plan, self.result)
        dup = io.BytesIO(self.pack(without_streams))
        with warnings.catch_warnings(), zipfile.ZipFile(dup, "a") as archive:
            warnings.simplefilter("ignore", UserWarning)
            archive.writestr("manifest.json", raw)
        for bad in (good[:-1], good + b"x", dup.getvalue(), self.pack(files, zipfile.ZIP_DEFLATED),
                    good.replace(b"plan.json", b"evil.json", 1),
                    self.pack({**files, "manifest.json": b'{"schema":"wirepeek.plan-archive.v1",' + raw[1:]}),
                    self.pack({**files, "tx.raw": bytes(8193)}),
                    self.pack({**without_streams, "../PRIVATE": b"x"}), self.pack({"manifest.json": b"{}"})):
            with self.assertRaises(ValueError):
                verify(bad)
        path = self.plan.with_name("PRIVATE.zip")
        path.write_bytes(good[:-1])
        self.check_archive(path, 2)
        path.write_bytes(good)
        with patch("builtins.open", wraps=open) as reader, patch("subprocess.Popen") as start, \
                patch("socket.socket") as socket, patch("zipfile.ZipFile.extractall") as extract:
            self.assertEqual(verify(good), "consistent")
        for action in (reader, start, socket, extract):
            action.assert_not_called()

    def test_archive_reader_partial_limits_and_legacy_format(self):
        from archive_plan import collect
        from verify_plan_archive import verify
        import verify_evidence

        legacy = dict(schema="wirepeek.loopback.v1", files={},
                      run=dict(result="FAIL", stage="startup", error="RuntimeError"))
        old = self.pack({"manifest.json": json.dumps(legacy).encode()})
        self.assertEqual(verify_evidence.verify(old), legacy["run"])
        with self.assertRaises(ValueError):
            verify(old)

        r = self.report
        r.pop("tx")
        r.pop("rx")
        r.update(evidenceComplete=False, peerEOF=False, stage="disconnect", error="OSError")
        for tx, rx in ((bytes(8192), bytes(2 << 20)), (b"x", b"")):
            self.tx.write_bytes(tx)
            self.rx.write_bytes(rx)
            r["partial"] = dict(tx=summary(tx), rx=summary(rx))
            self.write(r)
            _, files = collect(*self.paths)
            self.assertEqual(verify(self.pack(files)), "insufficient")
        for key, size in (("tx.raw", True), ("rx.raw", False)):
            manifest = json.loads(files["manifest.json"])
            manifest["files"][key]["bytes"] = size
            with self.assertRaises(ValueError):
                verify(self.pack({**files, "manifest.json": json.dumps(manifest).encode()}))

    def check_archive_pair(self, left, right, expected):
        before = {p: p.read_bytes() for p in (left, right)}
        proc = subprocess.run([sys.executable, "-B", SCRIPT.with_name("verify_plan_archive.py"),
                               left, "--compare", right], capture_output=True, timeout=10)
        self.assertEqual(proc.returncode, 2 if expected["outcome"] == "invalid_evidence" else 1)
        self.assertEqual(proc.stderr, b"")
        self.assertEqual(json.loads(proc.stdout), expected)
        for path, data in before.items():
            self.assertEqual(path.read_bytes(), data)

    def test_compare_plan_archives(self):
        from archive_plan import collect, publish

        def package(name, paths):
            path = self.plan.with_name(name + ".zip")
            publish(path, collect(*paths)[1])
            return path

        old = package("PRIVATE", self.paths)
        same = dict(outcome="both_failed", firstChangedStep=None, sameExecutable=True,
                    stages=["exchange", "exchange"])
        self.check_archive_pair(old, old, same)
        missing = package("missing", self.paths[:2])
        self.check_archive_pair(missing, old, dict(outcome="insufficient"))
        corrupt = self.plan.with_name("bad.zip")
        corrupt.write_bytes(old.read_bytes()[:-1])
        for pair in ((corrupt, missing), (missing, corrupt)):
            self.check_archive_pair(*pair, dict(outcome="invalid_evidence"))

        self.write({**self.report, "stage": "shutdown", "error": "RuntimeError"})
        shutdown = package("shutdown", self.paths)
        self.check_archive_pair(shutdown, old, {**same, "stages": ["shutdown", "exchange"]})
        row = dict(self.report["steps"][0])
        row.pop("matchLine")
        row.update(result="WAIT_TIMEOUT", observedLine=2)
        self.tx.write_bytes(b"status\n")
        self.rx.write_bytes(b"READY\nREADY\n")
        self.report.update(steps=[row], executableSha256="a" * 64,
                           tx=summary(self.tx.read_bytes()), rx=summary(self.rx.read_bytes()))
        self.write(self.report)
        first = package("first", self.paths)
        self.check_archive_pair(old, first, {**same, "firstChangedStep": 1, "sameExecutable": False})
        self.plan.write_bytes(self.plan.read_bytes() + b" ")
        self.write({**self.report, "planSha256": sha(self.plan.read_bytes())})
        other = package("other", self.paths)
        self.check_archive_pair(first, other, dict(outcome="different_plan"))
        self.check_archive_pair(other, missing, dict(outcome="insufficient"))
