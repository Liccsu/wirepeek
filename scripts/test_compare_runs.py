"""Offline report comparison tests. No server or device required."""
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

import compare_runs as compare


def passed():
    return dict(result="PASS", tools=29, rx=6485, lines=131, trigger=125, sha256="1"*64,
                fixtureSha256="2"*64, executableSha256="3"*64, snapshotSha256="4"*64,
                artifacts="/private/local/logs")


def failed():
    return dict(result="FAIL", stage="capture", error="TimeoutError",
                fixtureSha256="2"*64, executableSha256="3"*64)


class CompareRuns(unittest.TestCase):
    def test_same_input_separates_program_changes_from_observations(self):
        a = passed()
        b = dict(a, executableSha256="5"*64, snapshotSha256="6"*64, artifacts="other")
        result = compare.compare(a, b)
        self.assertEqual(result["outcome"], "same_observations")
        self.assertEqual(result["sameExecutable"], False)
        self.assertEqual(result["changes"], {})
        self.assertNotIn("private", str(result))
        b.update(lines=132, sha256="a"*64)
        diff = compare.compare(a, b)
        self.assertEqual(diff["outcome"], "changed_observations")
        self.assertEqual(set(diff["changes"]), {"lines", "sha256"})
        self.assertEqual(diff["changes"]["lines"], [131, 132])

    def test_failure_transitions_do_not_infer_cause(self):
        self.assertEqual(compare.compare(passed(), failed())["outcome"], "pass_to_fail")
        self.assertEqual(compare.compare(failed(), passed())["outcome"], "fail_to_pass")
        both = compare.compare(failed(), dict(failed(), stage="replay"))
        self.assertEqual(both["outcome"], "both_failed")
        self.assertEqual(both["changes"]["stage"], ["capture", "replay"])

    def test_unknown_or_different_inputs(self):
        for other in [dict(failed(),fixtureSha256="f"*64), dict(result="FAIL", stage="startup", error="RuntimeError")]:
            result = compare.compare(passed(), other)
            self.assertEqual(result["outcome"], "incomparable")
            self.assertEqual(result["changes"], {})
        legacy = passed()
        del legacy["executableSha256"]
        self.assertEqual(compare.compare(legacy, passed())["outcome"], "incomparable")

    def test_cli_is_read_only_and_never_follows_artifact_paths(self):
        with tempfile.TemporaryDirectory() as tmp:
            a = Path(tmp)/"old.json"
            b = Path(tmp)/"new.json"
            a.write_text(json.dumps(passed()), encoding="utf8")
            def run(data):
                b.write_bytes(data)
                proc = subprocess.run([sys.executable, compare.__file__, str(a), str(b)],
                                      capture_output=True, timeout=10)
                self.assertFalse(proc.stderr)
                self.assertEqual(b.read_bytes(), data)
                self.assertNotIn(str(tmp).encode(), proc.stdout)
                self.assertNotIn(b"private", proc.stdout)
                return proc.returncode, json.loads(proc.stdout)
            self.assertEqual(run(a.read_bytes())[0], 0)
            self.assertEqual(run(json.dumps(failed()).encode())[0], 1)
            for bad in [b'{"result":"FAIL","result":"PASS"}', b'[]', b'{'*1500, b' '*70000,
                        b'{"result":"FAIL","stage":"private","error":"RuntimeError"}',
                        json.dumps(dict(passed(), rx=True)).encode(),
                        json.dumps(dict(passed(), sha256="NaN")).encode()]:
                self.assertEqual(run(bad), (2, {"outcome":"invalid_report"}))


    def test_contradictory_evidence_does_not_report_regression(self):
        for other in [dict(failed(), stage="startup"), dict(failed(), stage="archive"),
                      dict(failed(), archive="evidence.zip", archiveError="OSError"),
                      dict(failed(), snapshotSha256="a"*64),
                      dict(failed(), stage="verify_rx", rx=1, sha256="a"*64)]:
            with self.subTest(other=other), self.assertRaises(ValueError):
                compare.compare(passed(), other)

    def test_error_categories_are_compared_without_reflecting_untrusted_text(self):
        candidate = dict(failed(), error="PrivateMarker", cleanupError="TimeoutError")
        result = compare.compare(failed(), candidate)
        self.assertEqual(result["outcome"], "both_failed")
        self.assertEqual(result["changedErrors"], ["error", "cleanupError"])
        self.assertNotIn("PrivateMarker", str(result))

    def test_legacy_and_late_failure(self):
        old = dict(passed())
        del old["snapshotSha256"]
        self.assertEqual(compare.compare(old, passed())["outcome"], "same_observations")
        for stage in ["archive", "report"]:
            late = dict(passed(), result="FAIL", stage=stage, **{stage + "Error": "OSError"})
            self.assertEqual(compare.compare(passed(), late)["outcome"], "pass_to_fail")
