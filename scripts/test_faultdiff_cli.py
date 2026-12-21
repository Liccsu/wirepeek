"""Exercise the offline review CLI against actual MCP exports. No hardware."""
import hashlib
import json
import os
import struct
import subprocess
import unittest
from contextlib import ExitStack
from pathlib import Path

from wirepeek_edge_cases import client


def thumb_image(base, build):
    """Little-endian ARM ELF32 with a relocated Thumb function and GNU note."""
    image = bytearray(512)
    struct.pack_into("<16sHH5I6H", image, 0, b"\x7fELF\x01\x01\x01", 2, 40, 1,
                     0, 0, 52, 0, 52, 0, 0, 40, 5, 2)
    # Null section, code, shared string table, symbol table, build ID.
    names = b"\0handler\0.note.gnu.build-id\0"
    struct.pack_into("<10I", image, 92, 0, 1, 6, base, 260, 32, 0, 0, 2, 0)
    struct.pack_into("<10I", image, 132, 0, 3, 0, 0, 304, len(names), 0, 0, 1, 0)
    struct.pack_into("<10I", image, 172, 0, 2, 0, 0, 352, 32, 2, 1, 4, 16)
    struct.pack_into("<10I", image, 212, 9, 7, 0, 0, 400, 24, 0, 0, 4, 0)
    image[304:304 + len(names)] = names
    struct.pack_into("<IIIBBH", image, 368, 1, base + 1, 16, 0x12, 0, 1)
    struct.pack_into("<III4s8s", image, 400, 4, 8, 3, b"GNU\0", build)
    return image


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


@unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "set WIREPEEK_EXE to a local build")
class FaultDiffCLI(unittest.TestCase):
    def setUp(self):
        stack = ExitStack()
        self.addCleanup(stack.close)
        exe = Path(os.environ["WIREPEEK_EXE"]).resolve(strict=True)
        call, self.root = stack.enter_context(client(exe))
        self.pairs = []
        self.keys = []
        for index, name in enumerate("abc", 1):
            base = index * 0x1000
            build = bytes([index]) * 8
            trigger = f"HardFault PC=0x{base + 5:x} GNU_BUILD_ID={build.hex()}\r\n".encode()
            events = [b"warn link\r\n", b"error timeout\n"]
            if index == 3:
                events.reverse()
            events.append(f"warn sample-{name}\n".encode())
            raw = b"\x00\xff\n" + b"boot\n" * 96 + b"".join(events) + trigger + b"ok\n" * 30
            log = self.root / (name + ".raw")
            log.write_bytes(raw)
            snapshot = self.root / (name + ".json")
            firmware = self.root / (name + ".elf")
            firmware.write_bytes(thumb_image(base, build))
            baseline = call("list_captures")["lastId"]
            call("open_log", name=log.name, replace=True)
            fault = call("wait_for_capture", afterId=baseline, rule="HardFault", requireComplete=True)
            call("export_capture", id=fault["id"], name=snapshot.name)
            evidence = json.loads(snapshot.read_bytes())
            self.assertEqual(evidence["id"], fault["id"])
            lines = evidence["lines"]
            self.assertEqual(len(lines), 131)
            self.assertEqual(lines[100]["id"], fault["triggerId"])
            self.assertEqual(lines[100]["hex"], trigger.hex())
            self.assertEqual("".join(line["hex"] for line in lines), raw.hex())
            self.pairs.append((snapshot, firmware))
            self.keys.append(dict(snapshotSha256=digest(snapshot), firmwareSha256=digest(firmware)))

    def test_export(self):
        for field in ("snapshotSha256", "firmwareSha256"):
            self.assertEqual(len({key[field] for key in self.keys}), 3)

    def test_correction(self):
        exe = self.root / ("faultdiff.exe" if os.name == "nt" else "faultdiff")
        subprocess.run(["go", "build", "-o", exe, "./cmd/faultdiff"],
                       cwd=Path(__file__).resolve().parents[1], check=True, timeout=180)

        def cli(*args, reject=False, message="复核记录"):
            p = subprocess.run([exe, *args], cwd=self.root, capture_output=True, timeout=40)
            if reject:
                self.assertEqual(p.returncode, 1)
                self.assertEqual(p.stdout, b"")
                self.assertIn(message.encode(), p.stderr)
                return
            self.assertEqual(p.returncode, 0, p.stderr)
            return json.loads(p.stdout)

        files = [path for pair in self.pairs for path in pair]
        original = {path: digest(path) for path in files}

        def review(i, j, choice):
            a, x = self.pairs[i]
            b, y = self.pairs[j]
            note = self.root / f"{i}-{j}-{choice}.json"
            cli("-before", a, "-before-elf", x, "-after", b, "-after-elf", y,
                "-decision", choice, "-save-review", note)
            self.assertEqual(json.loads(note.read_bytes()), dict(
                schema="wirepeek.fault-review.v1", before=self.keys[i], after=self.keys[j], decision=choice))
            original[note] = digest(note)
            return note

        split = review(0, 1, "separate")
        ac = review(0, 2, "same")
        bc = review(1, 2, "same")

        def group(ab, *pairs, reject=False):
            return cli("group", "-apply-reviews", "-review", bc, "-review", ab, "-review", ac,
                       "--", *pairs, reject=reject)

        conflict = group(split, *files)
        self.assertEqual(conflict["reviewDisagreements"], [[1, 2]])
        self.assertEqual(conflict["reviewConflicts"], [[1, 3, 2]])
        self.assertEqual(conflict["appliedReviews"], dict(sameGroups=[], separatePairs=[], withheldGroups=[[1, 2, 3]]))
        same = review(0, 1, "same")
        fixed = group(same, *files)
        self.assertEqual(fixed["reviewDisagreements"], [])
        self.assertEqual(fixed["reviewConflicts"], [])
        self.assertEqual(fixed["appliedReviews"], dict(sameGroups=[[1, 2, 3]], separatePairs=[], withheldGroups=[]))
        for report, ab_choice in ((conflict, "separate"), (fixed, "same")):
            self.assertEqual(report["candidates"], [[1, 2, 3]])
            self.assertEqual(report["reviews"], [
                dict(before=2, after=3, decision="same"),
                dict(before=1, after=2, decision=ab_choice),
                dict(before=1, after=3, decision="same"),
            ])
            self.assertEqual(len(report["cases"]), 3)
            for case, key in zip(report["cases"], self.keys):
                self.assertEqual({field: case[field] for field in key}, key)
                self.assertEqual(case["buildIdComparison"], "equal")
                self.assertEqual((case["function"], case["offset"]), ("handler", 4))

        report = self.root / "group.json"
        report.write_text(json.dumps(conflict), encoding="utf-8")
        original[report] = digest(report)
        lookup = ["lookup", "-report", report, "-context", "3", "--", "1", *self.pairs[0], "3", *self.pairs[2]]
        result = cli(*lookup)
        self.assertEqual((result["beforeCase"], result["afterCase"]), (1, 3))
        pair = result["comparison"]
        self.assertEqual(pair, cli("-before", files[0], "-before-elf", files[1],
                                   "-after", files[4], "-after-elf", files[5], "-context", "3"))
        self.assertNotIn("decision", pair)
        for side, index in (("before", 0), ("after", 2)):
            history = pair[side]["context"]
            self.assertEqual((history["scanned"], history["stop"]), (3, "limit"))
            lines = json.loads(self.pairs[index][0].read_bytes())["lines"][97:100]
            self.assertEqual([(e["lineId"], e["sha256"]) for e in history["events"]],
                             [(l["id"], hashlib.sha256(bytes.fromhex(l["hex"])).hexdigest()) for l in lines])
            self.assertEqual(pair["eventChanges"][side + "Only"], [lines[-1]["id"]])
        self.assertEqual(pair["eventChanges"]["sharedOrder"], "different")
        cli(*lookup[:6], "1", *self.pairs[2], "3", *self.pairs[0], reject=True, message="指纹")
        changed_snapshot = self.root / "changed.json"
        changed_snapshot.write_bytes(files[0].read_bytes() + b" ")
        cli(*lookup[:7], changed_snapshot, *lookup[8:], reject=True, message="指纹")

        # Change only padding. Even a still-matching build ID and symbol
        # must not allow reuse of a review bound to another file digest.
        changed = self.root / "changed.elf"
        changed.write_bytes(files[-1].read_bytes()[:-1] + b"\x01")
        altered = files[:-1] + [changed]
        self.assertEqual(cli("group", "--", *altered)["candidates"], [[1, 2, 3]])
        group(same, *altered, reject=True)
        cli(*lookup[:-1], changed, reject=True, message="指纹")
        for path, expected in original.items():
            self.assertEqual(digest(path), expected)


@unittest.skipUnless(os.getenv("WIREPEEK_EXE"), "set WIREPEEK_EXE to a local build")
class TargetCLI(unittest.TestCase):
    def setUp(self):
        stack = ExitStack()
        self.addCleanup(stack.close)
        call, self.root = stack.enter_context(client(Path(os.environ["WIREPEEK_EXE"]).resolve(strict=True)))
        self.inputs = []
        for index, build in enumerate((b"abcdefgh", b"newbuild")):
            trigger = f"HardFault DEVICE_ID=ABCD1234 GNU_BUILD_ID={build.hex().upper()}\r\n".encode()
            raw = b"\x00\xff\n" + b"boot\n" * 99 + trigger + b"ok\n" * 30
            log = self.root / f"private{index}.raw"
            log.write_bytes(raw)
            snapshot = log.with_suffix(".json")
            firmware = log.with_suffix(".elf")
            firmware.write_bytes(thumb_image(0x1000, build))
            baseline = call("list_captures")["lastId"]
            call("open_log", name=log.name, replace=True)
            hit = call("wait_for_capture", afterId=baseline, requireComplete=True)
            call("export_capture", id=hit["id"], name=snapshot.name)
            lines = json.loads(snapshot.read_bytes())["lines"]
            self.assertEqual(lines[100]["hex"], trigger.hex())
            self.assertEqual("".join(line["hex"] for line in lines), raw.hex())
            self.inputs.append((snapshot, log, firmware))

    def test_export_without_pc(self):
        self.assertNotEqual(digest(self.inputs[0][2]), digest(self.inputs[1][2]))

    def test_check_target(self):
        exe = self.root / ("faultdiff.exe" if os.name == "nt" else "faultdiff")
        subprocess.run(["go", "build", "-o", exe, "./cmd/faultdiff"],
                       cwd=Path(__file__).resolve().parents[1], check=True, timeout=180)

        def check(files, outcome, device="abcd1234"):
            before = [digest(path) for path in files]
            proc = subprocess.run([exe, "check-target", "-device-id", device, "--", *files],
                                  cwd=self.root, capture_output=True, timeout=40)
            self.assertEqual(proc.returncode, 0 if outcome == "consistent" else 1, proc.stderr)
            for secret in (b"private", b"abcd1234", b"hardfault", b"gnu_build_id"):
                self.assertNotIn(secret, (proc.stdout + proc.stderr).lower())
            result = json.loads(proc.stdout)
            self.assertEqual(result["outcome"], outcome)
            self.assertIs(result["authenticated"], False)
            self.assertEqual([result[k] for k in ("snapshotSha256", "rxSha256", "firmwareSha256")], before)
            self.assertEqual([digest(path) for path in files], before)
            return result

        a, b = self.inputs
        for files in self.inputs:
            report = check(files, "consistent")
            for key in ("deviceIdComparison", "rxComparison", "buildIdComparison"):
                self.assertEqual(report[key], "equal")
        self.assertEqual(check(a, "conflict", "1234abcd")["deviceIdComparison"], "different")
        self.assertEqual(check((*a[:2], b[2]), "conflict")["buildIdComparison"], "different")
        self.assertEqual(check((a[0], b[1], a[2]), "conflict")["rxComparison"], "different")
        self.assertEqual(check((a[0], a[1], self.without_id(a[2])), "insufficient")["buildIdComparison"], "unknown")

    def without_id(self, image):
        output = self.root / "stripped.elf"
        data = bytearray(image.read_bytes())
        data[416:424] = bytes(8)
        output.write_bytes(data)
        return output
