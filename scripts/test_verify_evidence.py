"""Run from the checkout. WIREPEEK_EXE must point to a local WirePeek build."""
import hashlib
import io
import json
import warnings
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
import zipfile


class OfflineEvidence(unittest.TestCase):
    @unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "requires WirePeek build")
    def test_valid_zip_crc_is_not_the_manifest_digest(self):
        with tempfile.TemporaryDirectory() as tmp:
            result = subprocess.run([sys.executable, "examples/mcp_harness.py", "--archive",
                                     "--output", tmp, "--wirepeek", os.environ["WIREPEEK_EXE"]],
                                    capture_output=True, check=True, timeout=45)
            report = json.loads(result.stdout)
            root = Path(report["artifacts"])
            good = root / report["archive"]
            changed = root / "changed.zip"
            with zipfile.ZipFile(good) as src, zipfile.ZipFile(changed, "x") as dst:
                for item in src.infolist():
                    data = src.read(item)
                    if item.filename == "rx.raw":
                        data = bytes([data[0] ^ 1]) + data[1:]
                    dst.writestr(item.filename, data)
            with zipfile.ZipFile(changed) as archive:
                self.assertIsNone(archive.testzip())
            before = set(root.iterdir())
            for path, ok in ((good, True), (changed, False)):
                check = subprocess.run([sys.executable, "-B", "scripts/verify_evidence.py", str(path)],
                                       capture_output=True, timeout=10)
                self.assertEqual(check.returncode, 0 if ok else 2, check.stderr)
                self.assertEqual(json.loads(check.stdout)["outcome"], "consistent" if ok else "invalid_evidence")
                self.assertEqual(set(root.iterdir()), before)
                self.assertNotIn(str(root).encode(), check.stdout)


def package(files, run, *, mutate=None, compression=zipfile.ZIP_STORED):
    manifest = {"schema": "wirepeek.loopback.v1", "run": run, "files": {
        k: {"size": len(v), "sha256": hashlib.sha256(v).hexdigest()} for k, v in files.items()}}
    if mutate:
        mutate(manifest)
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w", compression=compression) as z:
        for key, data in files.items():
            z.writestr(key, data)
        z.writestr("manifest.json", json.dumps(manifest))
    return buf.getvalue()


class VerifyEvidence(unittest.TestCase):
    def setUp(self):
        import verify_evidence
        self.verify = verify_evidence.verify
        self.run_info = dict(result="FAIL", stage="startup", error="RuntimeError")

    def test_partial_failure_is_distinct_from_a_passing_run(self):
        for files in ({}, {"rx.raw": b"\xff\0"}):
            self.assertEqual(self.verify(package(files, self.run_info)), self.run_info)

    def test_mismatched_metadata(self):
        for change in (lambda m: m.update(schema="unknown"),
                       lambda m: m["run"].update(artifacts="/private"),
                       lambda m: m["files"].clear(),
                       lambda m: m["files"]["rx.raw"].update(size=True),
                       lambda m: m["files"]["rx.raw"].update(sha256="0"*64),
                       lambda m: m["run"].update(tools=29),
                       lambda m: m["run"].update(result="PASS")):
            with self.assertRaises(ValueError):
                self.verify(package({"rx.raw": b"x"}, dict(self.run_info), mutate=change))

    def test_recheck_already_verified_files(self):
        run = dict(result="FAIL", stage="replay", error="TimeoutError", rx=1,
                   executableSha256="0"*64, fixtureSha256="1"*64,
                   sha256=hashlib.sha256(b"x").hexdigest(), snapshotSha256=hashlib.sha256(b"{}").hexdigest())
        files = {"rx.raw": b"x", "fault.json": b"{}", "rx.raw.wpidx": b"index"}
        self.assertEqual(self.verify(package(files, run)), run)
        for bad in ({}, {"rx.raw": b"x"}, dict(files, **{"rx.raw": b"y"}), dict(files, **{"fault.json": b"[]"})):
            with self.assertRaises(ValueError):
                self.verify(package(bad, run))

    def test_only_bounded_harness_archives(self):
        blob = package({}, self.run_info)
        dup = io.BytesIO(blob)
        with warnings.catch_warnings(), zipfile.ZipFile(dup, "a") as z:
            warnings.simplefilter("ignore", UserWarning)
            z.writestr("manifest.json", "{}")
        for bad in (blob[:-1], b"x"+blob, blob+b"x", dup.getvalue(),
                    package({"../rx.raw": b"x"}, self.run_info),
                    package({"rx.raw.wpidx": bytes((1 << 20)+1)}, self.run_info),
                    package({}, self.run_info, compression=zipfile.ZIP_DEFLATED)):
            with self.assertRaises(ValueError):
                self.verify(bad)

    def test_directory_record_must_fit_exactly(self):
        blob = package({}, self.run_info)
        start = blob.index(b"PK\x01\x02")
        for field in (28, 30, 32, 34):
            damaged = bytearray(blob)
            damaged[start + field] += 1
            with self.subTest(field=field), self.assertRaises(ValueError):
                self.verify(bytes(damaged))

    def test_invalid_input_leaks_no_path_or_traceback(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "private.zip"
            path.write_bytes(b"PK" + bytes(500))
            check = subprocess.run([sys.executable, "-B", str(Path(__file__).with_name("verify_evidence.py")),
                                    str(path)], capture_output=True, timeout=10)
            self.assertEqual(check.returncode, 2)
            self.assertEqual(json.loads(check.stdout), {"outcome": "invalid_evidence"})
            self.assertFalse(check.stderr)


if __name__ == "__main__":
    unittest.main()
