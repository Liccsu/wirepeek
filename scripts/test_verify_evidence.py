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


def frame(i):
    return b"private\x00\xff%d\r\n" % i


def recording(trigger=125):
    return b"".join(frame(i) for i in range(1, trigger + 31))


def snapshot(trigger=125):
    lines = [{"id": i, "hex": frame(i).hex(), "continued": False, "text": f"private·�{i}"}
             for i in range(trigger - 100, trigger + 31)]
    lines[100]["trigger"] = 7
    return dict(id=7, triggerId=trigger, before=100, after=30, complete=True,
                rule="HardFault", reason="", lines=lines, metadata={"transport": "tcp-client"})


def passing(fault, trigger=125, raw=None, **changes):
    files = {"rx.raw": recording(trigger) if raw is None else raw, "fault.json": fault}
    run = dict(result="PASS", trigger=trigger, lines=131, tools=29, rx=len(files["rx.raw"]),
               executableSha256="1"*64, fixtureSha256="2"*64,
               sha256=hashlib.sha256(files["rx.raw"]).hexdigest(),
               snapshotSha256=hashlib.sha256(fault).hexdigest())
    run.update(changes)
    return package(files, run)


class VerifyEvidence(unittest.TestCase):
    def setUp(self):
        import verify_evidence
        self.verify = verify_evidence.verify
        self.run_info = dict(result="FAIL", stage="startup", error="RuntimeError")

    def test_pass_counts_must_match_snapshot(self):
        for trigger in (101, 126):
            fault = json.dumps(snapshot(trigger)).encode()
            self.assertEqual(self.verify(passing(fault, trigger))["trigger"], trigger)
            for bad in (passing(fault, trigger+1), passing(fault, trigger, lines=132)):
                with self.subTest(trigger=trigger), self.assertRaises(ValueError):
                    self.verify(bad)

    def test_rehashed_invalid_snapshot(self):
        for update in (dict(triggerId=126), dict(triggerId=125.0), dict(before=-1),
                       dict(before=131), dict(before=100.0), dict(before=True),
                       dict(after=29), dict(after=30.0), dict(complete=1), dict(complete=False),
                       dict(id=7.0), dict(id=True), dict(id=8), dict(timed=True), dict(timed=0),
                       dict(rule="Watchdog"), dict(reason="truncated"), dict(metadata=None),
                       dict(metadata={"transport": "serial"}), dict(lines={}), dict(lines=[]),
                       dict(lines=snapshot()["lines"][:-1])):
            with self.subTest(update=update.keys()), self.assertRaises(ValueError):
                self.verify(passing(json.dumps(dict(snapshot(), **update)).encode()))
        for i, row in ((100, None), (100, {}), (100, {"id": 125.0}), (100, {"id": 126}),
                       (100, {"id": 125}), (100, {"id": 125, "trigger": 7.0}),
                       (100, {"id": 125, "trigger": 8}), (0, {"id": True}), (1, {"id": 25}), (130, {"id": 154})):
            fault = snapshot()
            fault["lines"][i] = row
            with self.subTest(i=i, row=row), self.assertRaises(ValueError):
                self.verify(passing(json.dumps(fault).encode()))

    def test_pass_window_cannot_cross_session_or_gap(self):
        fault = snapshot()
        fault["lines"][0]["session"] = "new connection"
        self.assertEqual(self.verify(passing(json.dumps(fault).encode()))["trigger"], 125)
        for update in (dict(beforeReason="interrupted"), dict(afterMs=-1), dict(beforeMs=False),
                       dict(metadata=dict(transport="tcp-client", trigger_prefix_missing="true"))):
            with self.subTest(update=update), self.assertRaises(ValueError):
                self.verify(passing(json.dumps(dict(fault, **update)).encode()))
        for index, field, value in ((0, "gap", 1), (51, "gap", False), (51, "session", "new connection")):
            bad = snapshot()
            bad["lines"][index][field] = value
            with self.subTest(index=index, field=field), self.assertRaises(ValueError):
                self.verify(passing(json.dumps(bad).encode()))

    def test_pass_hex_must_match_raw_frame_by_id(self):
        fault = snapshot()
        raw = recording()
        start = raw.index(frame(25))
        window = raw[start:]
        for i in (0, 100, 130):
            bad = snapshot()
            line = bad["lines"][i]
            line["hex"] = "00" + line["hex"][2:]
            with self.subTest(i=i), self.assertRaises(ValueError):
                self.verify(passing(json.dumps(bad).encode()))
        for value in (None, True, "", "00", "zz", "1", " " + frame(25).hex()):
            bad = snapshot()
            bad["lines"][0]["hex"] = value
            with self.subTest(value=value), self.assertRaises(ValueError):
                self.verify(passing(json.dumps(bad).encode()))
        del fault["lines"][0]["hex"]
        with self.assertRaises(ValueError):
            self.verify(passing(json.dumps(fault).encode()))

        good = json.dumps(snapshot()).encode()
        self.verify(passing(good, raw=raw + b"more\n"))
        for changed in (raw[:-1], b"extra\n" + raw, raw[:start] + b"x" + window,
                        raw[:start] + b"wrong\n" + window, raw[:start] + window[1:] + window):
            with self.subTest(size=len(changed)), self.assertRaises(ValueError):
                self.verify(passing(good, raw=changed))

    def test_pass_hex_after_split_prefix(self):
        fault = snapshot(102)
        first = fault["lines"][0]
        # A 4096-byte frame before the window defers a UTF-8 lead byte.
        prefix = b"x"*4095
        tail = b"\xe4\xb8\xad\r\n"
        raw = prefix + tail + recording(102)[len(frame(1)+frame(2)):]
        first.update(hex=tail.hex().upper(), text="中")
        self.verify(passing(json.dumps(fault).encode(), 102, raw))
        for invalid in (0, True, None):
            first["continued"] = invalid
            with self.subTest(invalid=invalid), self.assertRaises(ValueError):
                self.verify(passing(json.dumps(fault).encode(), 102, raw))
        del first["continued"]
        with self.assertRaises(ValueError):
            self.verify(passing(json.dumps(fault).encode(), 102, raw))

    def test_pass_hex_frame_boundaries(self):
        fault = snapshot(101)
        first, second = fault["lines"][:2]
        first["hex"], second["hex"] = first["hex"][:-2], "0a" + second["hex"]
        with self.assertRaises(ValueError):
            self.verify(passing(json.dumps(fault).encode(), 101))
        for lead, text in ((b"", "�"), (b"\xe4", "��"), (b"\xe4\xb8", "一"),
                           (b"\xf0\x90\x80", "𐀀"), (b"\xed\xa0", "�"), (b"\xff", "�")):
            pending = lead if lead not in (b"\xed\xa0", b"\xff") else b""
            chunk = b"x"*(4096-len(lead)) + lead
            first.update(hex=chunk[:4096-len(pending)].hex(), continued=True)
            first["text"] = "x"*(4096-len(lead)) + ("�"*len(lead) if not pending else "")
            second.update(hex=(pending + b"\x80\n").hex(), text=text)
            raw = chunk + b"\x80\n" + recording(101)[len(frame(1)+frame(2)):-2]
            fault["lines"][-1]["hex"] = frame(131)[:-2].hex()
            with self.subTest(lead=lead):
                self.verify(passing(json.dumps(fault).encode(), 101, raw))
                first["continued"] = False
                with self.assertRaises(ValueError):
                    self.verify(passing(json.dumps(fault).encode(), 101, raw))

    def test_rehashed_snapshot_text(self):
        for i, value in ((0, None), (1, False), (100, "HardFault PC=0x0800ffff"),
                         (130, ""), (130, "private·�155\r"), (130, "\udcff")):
            fault = snapshot()
            fault["lines"][i]["text"] = value
            with self.subTest(i=i, value=value), self.assertRaises(ValueError):
                self.verify(passing(json.dumps(fault).encode()))
        fault = snapshot()
        del fault["lines"][0]["text"]
        with self.assertRaises(ValueError):
            self.verify(passing(json.dumps(fault).encode()))
        for encoding in ("", "utf-8", "gbk", "gb18030", None):
            fault = snapshot()
            fault["metadata"]["receive_encoding"] = encoding
            archive = passing(json.dumps(fault).encode())
            if encoding in ("", "utf-8"):
                self.verify(archive)
            else:
                with self.subTest(encoding=encoding), self.assertRaises(ValueError):
                    self.verify(archive)

    def test_display_text_from_recorded_bytes(self):
        prefix = recording()[:-len(frame(155))]
        for raw, expected in ((b"\n", ""), (b"\r\n", ""), (b"a\r\r\n", "a·"),
                              (b"a\rb\r", "a·b"), (b"\x00\t\x1f\x7f\xc2\x85\n", "·\t··\x85"),
                              (b"\xe4\xb8", "��"), (b"\xed\xa0\x80\n", "���"),
                              (b"\xf0\x90\x80x\n", "���x"), (" 中😀e\u0301 ".encode(), " 中😀e\u0301 "),
                              (b"x"*4095 + b"\r", "x"*4095)):
            fault = snapshot()
            row = fault["lines"][-1]
            row.update(hex=raw.hex(), continued=len(raw) == 4096, text=expected)
            with self.subTest(size=len(raw), hex=raw[:10].hex()):
                self.verify(passing(json.dumps(fault).encode(), raw=prefix+raw))
                row["text"] += " "
                with self.assertRaises(ValueError):
                    self.verify(passing(json.dumps(fault).encode(), raw=prefix+raw))

    def test_snapshot_json_limits(self):
        raw = json.dumps(snapshot()).encode()
        limit = 8 << 20
        self.assertEqual(self.verify(passing(raw.ljust(limit)))["result"], "PASS")
        escaped = dict(snapshot(), text='\\"[{,:'*18000)
        self.assertEqual(self.verify(passing(json.dumps(escaped).encode()))["trigger"], 125)
        for bad in (b"{}", b"[]", b"\xff", raw[:-1], raw.ljust(limit+1),
                    b'{"triggerId":125,' + raw[1:], raw.replace(b'"id": 25', b'"id":25,"id":25'),
                    b'{"x":[[[[[[0]]]]]],' + raw[1:], b'{"x":' + b'9'*1000 + b',' + raw[1:],
                    b'{"x":NaN,' + raw[1:], b'{"x":[' + b'0,'*150000 + b'1],' + raw[1:]):
            with self.subTest(size=len(bad)), self.assertRaises(ValueError):
                self.verify(passing(bad))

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



class CompareEvidence(unittest.TestCase):
    def check_pair(self, baseline, candidate, expected):
        with tempfile.TemporaryDirectory() as tmp:
            a, b = Path(tmp)/"private-a.zip", Path(tmp)/"private-b.zip"
            a.write_bytes(baseline)
            b.write_bytes(candidate)
            proc = subprocess.run([sys.executable, "-B", str(Path(__file__).with_name("verify_evidence.py")),
                                   str(a), "--compare", str(b)], capture_output=True, timeout=10)
            self.assertEqual(proc.returncode, expected, proc.stderr)
            self.assertFalse(proc.stderr)
            self.assertNotIn(b"private", proc.stdout)
            self.assertEqual(set(a.parent.iterdir()), {a, b})
            self.assertEqual((a.read_bytes(), b.read_bytes()), (baseline, candidate))
            return json.loads(proc.stdout)

    def test_ordered_comparison_uses_only_verified_members(self):
        fault = json.dumps(snapshot()).encode()
        old = passing(fault)
        same = self.check_pair(old, passing(fault, executableSha256="0"*64), 0)
        self.assertEqual(same["outcome"], "same_observations")
        self.assertFalse(same["sameExecutable"])
        self.assertEqual(same["raw"], {"sizes": [len(recording())]*2, "firstDifference": None})
        partial = dict(result="FAIL", stage="capture", error="TimeoutError",
                       fixtureSha256="2"*64, executableSha256="3"*64)
        for raw, expected in [(b"private", 7), (b"private\x00\x7f", 8), (b"", 0)]:
            new = package({"rx.raw": raw}, partial)
            result = self.check_pair(old, new, 1)
            self.assertEqual(result["outcome"], "pass_to_fail")
            self.assertEqual(result["raw"], {"sizes": [len(recording()), len(raw)], "firstDifference": expected})
            self.assertEqual(self.check_pair(new, old, 1)["outcome"], "fail_to_pass")
        self.assertNotIn("raw", self.check_pair(old, package({}, partial), 1))
        changed = passing(fault, fixtureSha256="3"*64)
        result = self.check_pair(old, changed, 1)
        self.assertEqual(result["outcome"], "incomparable")
        self.assertNotIn("raw", result)

    def test_inconsistent_pass_stops_comparison(self):
        fault = json.dumps(snapshot()).encode()
        good = passing(fault)
        changed = snapshot()
        changed["lines"][0]["hex"] = "00" + changed["lines"][0]["hex"][2:]
        forged = snapshot()
        forged["lines"][100]["text"] = "HardFault PC=0x0800ffff"
        for bad in (passing(fault, trigger=126), passing(fault, lines=132),
                    passing(json.dumps(forged).encode()),
                    passing(json.dumps(changed).encode())):
            for pair in ((bad, good), (good, bad)):
                self.assertEqual(self.check_pair(*pair, 2), {"outcome": "invalid_evidence"})

    def test_invalid_archive_on_either_side_stops_comparison(self):
        run = dict(result="FAIL", stage="startup", error="RuntimeError")
        valid = package({}, run)
        invalid = package({"rx.raw": b"private"}, run, mutate=lambda m: m["files"].clear())
        for pair in ((valid, invalid), (invalid, valid)):
            self.assertEqual(self.check_pair(*pair, 2), {"outcome": "invalid_evidence"})


if __name__ == "__main__":
    unittest.main()
