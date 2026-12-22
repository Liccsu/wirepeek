#!/usr/bin/env python3
"""Verify a WirePeek loopback v1 ZIP offline, without extracting any files."""

import argparse
import hashlib
import io
import json
import re
import stat
import struct
import zipfile
from pathlib import Path

from compare_runs import HASHES, MAX_REPORT, STAGES, compare, read_regular, require, unique, validate

LIMITS = {"rx.raw": 2 << 20, "rx.raw.wpidx": 1 << 20, "fault.json": 8 << 20,
          "manifest.json": MAX_REPORT}
MAX_ARCHIVE = sum(LIMITS.values()) + 1024


def members(data, limits=LIMITS):
    try:
        return _members(data, limits)
    except (zipfile.BadZipFile, NotImplementedError, struct.error, OSError, EOFError) as exc:
        raise ValueError("invalid archive") from exc


def _members(data, limits):
    # Limit the directory BEFORE ZipFile builds an object for every entry.
    # The harness writes plain, seekable ZIP_STORED files without ZIP64.
    require(22 <= len(data) <= sum(limits.values()) + 1024)
    sig, disk, start, count, total, size, offset, comment = struct.unpack_from("<4s4H2IH", data, len(data)-22)
    require(sig == b"PK\x05\x06" and disk == start == comment == 0 and 1 <= count == total <= len(limits))
    require(size <= 512 and offset + size == len(data)-22 and data[-42:-38] != b"PK\x06\x07")
    with zipfile.ZipFile(io.BytesIO(data)) as z:
        require(len(z.infolist()) == count)
        pos = 0
        central = offset
        names = set()
        for item in z.infolist():
            name = item.orig_filename
            require(name in limits and name not in names and item.filename == name)
            require(item.header_offset == pos and not (item.extra or item.comment or item.flag_bits))
            require(item.compress_type == zipfile.ZIP_STORED and item.compress_size == item.file_size <= limits[name])
            require(stat.S_IFMT(item.external_attr >> 16) in (0, stat.S_IFREG) and not item.external_attr & 0x10)
            # Check the local record too. ZIP readers often trust just the directory.
            flags, method, crc, packed, length, n, extra = struct.unpack_from("<HH4xIIIHH", data, pos+6)
            require((flags, method, crc, packed, length, n, extra) ==
                    (0, 0, item.CRC, item.file_size, item.file_size, len(name), 0))
            # zipfile permits short reads of a final directory entry.
            require(struct.unpack_from("<4H", data, central+28) == (n, 0, 0, 0))
            central += 46 + n
            names.add(name)
            pos += 30 + n + length
        require(pos == offset and central == len(data)-22 and "manifest.json" in names)
        return {item.filename: z.read(item) for item in z.infolist()}


def snapshot_integer(token):
    # Go exports at most uint64. Bound conversion on older Python versions too.
    require(len(token) <= 20)
    return int(token)


def invalid_constant(token):
    raise ValueError("invalid JSON constant")


# stream.Framer retains up to three bytes of an unfinished UTF-8 sequence
# at a full frame. Invalid sequences (including ED A0) are already complete
# to Go's utf8.FullRune, even if some Python decoders would wait for more.
MAX_LINE_BYTES = 4096
UTF8_PENDING = re.compile(
    rb"(?:[\xc2-\xf4]|\xe0[\xa0-\xbf]|[\xe1-\xec\xee-\xef][\x80-\xbf]|\xed[\x80-\x9f]"
    rb"|(?:\xf0[\x90-\xbf]|[\xf1-\xf3][\x80-\xbf]|\xf4[\x80-\x8f])[\x80-\xbf]?)\Z"
)


# stream.display replaces each malformed UTF-8 byte separately. Python's
# "replace" can collapse an incomplete sequence into one replacement.
DISPLAY_CHARS = {code: "·" for code in range(32) if code != 9}
DISPLAY_CHARS[127] = "·"
DISPLAY_CHARS.update(dict.fromkeys(range(0xdc80, 0xdd00), "�"))


def display_text(frame):
    content = frame.removesuffix(b"\n").removesuffix(b"\r")
    return content.decode("utf-8", "surrogateescape").translate(DISPLAY_CHARS)


def check_window(recording, lines):
    # The fixed harness starts recording before its sole connection. Line
    # IDs count from one, including frames before the capture window.
    first, last = lines[0]["id"], lines[-1]["id"]
    require(last <= len(recording))
    start = 0
    for number in range(1, last + 1):
        require(start < len(recording))
        end = start + MAX_LINE_BYTES
        lf = recording.find(b"\n", start, end)
        continued = lf < 0 and end <= len(recording)
        if continued:
            pending = UTF8_PENDING.search(recording, end - 3, end)
            if pending:
                end = pending.start()
        else:
            end = lf + 1 if lf >= 0 else len(recording)
        if number >= first:
            line = lines[number - first]
            require(line.get("continued") is continued)
            value = line.get("hex")
            require(type(value) is str and len(value) == 2 * (end - start))
            frame = recording[start:end]
            require(value.isascii() and value.lower() == frame.hex())
            require(line.get("text") == display_text(frame))
        start = end


def check_snapshot(raw, run, recording):
    # The byte cap alone allows millions of tiny JSON objects. Count containers
    # and separators outside strings before allocating the decoded object tree.
    budget = 65536
    depth = 0
    quoted = escaped = False
    for byte in raw:
        if escaped:
            escaped = False
        elif quoted and byte == 92:  # backslash
            escaped = True
        elif byte == 34:  # double quote
            quoted = not quoted
        elif not quoted:
            if byte in b"[{":
                depth += 1
                require(depth <= 6)  # Match stream.checkShape.
            elif byte in b"]}":
                depth -= 1
                require(depth >= 0)
            if byte in b"[{,:":
                budget -= 1
                require(budget >= 0)
    fault = json.loads(raw.decode("utf-8"), object_pairs_hook=unique,
                       parse_constant=invalid_constant, parse_int=snapshot_integer)
    require(type(fault) is dict)
    for key in ("triggerId", "before", "after"):
        require(type(fault.get(key)) is int)
    # wirepeek.loopback.v1 uses the fixed complete window in mcp_harness.py.
    before, after = fault["before"], fault["after"]
    require((before, after) == (100, 30) and fault.get("complete") is True)
    require(fault.get("rule") == "HardFault" and fault.get("reason", "") == "")
    require(fault.get("timed", False) is False and fault.get("beforeReason", "") == "")
    for key in ("beforeMs", "afterMs"):
        if key in fault:
            require(type(fault[key]) is int and 0 <= fault[key] < 2**63)
    metadata = fault.get("metadata")
    require(type(metadata) is dict and metadata.get("transport") == "tcp-client")
    # The fixed harness connects with the default UTF-8 receive codec.
    require(metadata.get("receive_encoding", "") in ("", "utf-8"))
    require(metadata.get("trigger_prefix_missing", "false") == "false")
    lines = fault.get("lines")
    require(type(lines) is list and len(lines) == run["lines"] == before + 1 + after)
    require(fault["triggerId"] == run["trigger"])
    for i, line in enumerate(lines):
        require(type(line) is dict and type(line.get("id")) is int)
        require(0 < line["id"] == run["trigger"] - before + i < 2**53)
        gap, session = line.get("gap", 0), line.get("session", "")
        require(type(gap) is int and gap == 0)
        require(type(session) is str and (i == 0 or session == ""))
    require(type(fault.get("id")) is int and type(lines[before].get("trigger")) is int)
    require(0 < lines[before]["trigger"] == fault["id"] < 2**53)
    check_window(recording, lines)


def verified_contents(data):
    files = members(data)
    manifest = json.loads(files.pop("manifest.json").decode("utf-8"), object_pairs_hook=unique)
    require(type(manifest) is dict and manifest.keys() == {"schema", "run", "files"})
    require(manifest["schema"] == "wirepeek.loopback.v1")
    listed = manifest["files"]
    require(type(listed) is dict and listed.keys() == files.keys())
    for name, raw in files.items():
        info = listed[name]
        require(type(info) is dict and type(info.get("size")) is int)
        require(info == {"size": len(raw), "sha256": hashlib.sha256(raw).hexdigest()})

    run = manifest["run"]
    validate(run)
    require(not run.keys() & {"artifacts", "archive", "archiveError", "reportError"})
    if run["result"] == "PASS":
        require(all(k in run for k in HASHES))
    else:
        require(not run.keys() & {"tools", "trigger", "lines"})
        require(run["stage"] not in ("output", "archive", "report"))
        for key, stage in (("executableSha256", "discovery"), ("fixtureSha256", "text_exchange"),
                           ("sha256", "verify_capture"), ("snapshotSha256", "replay")):
            if STAGES.index(run["stage"]) >= STAGES.index(stage):
                require(key in run)
    for name, key in (("rx.raw", "sha256"), ("fault.json", "snapshotSha256")):
        if key in run:
            require(name in listed and run[key] == listed[name]["sha256"])
    if "rx" in run:
        require(run["rx"] == listed["rx.raw"]["size"])
    if run["result"] == "PASS":
        check_snapshot(files["fault.json"], run, files["rx.raw"])
    return run, files.get("rx.raw")


def verify(data):
    return verified_contents(data)[0]


def compare_archives(baseline, candidate):
    # Keep only the verified RAW from each bounded read. Never reopen a
    # member by path or follow a link to a separate result.json.
    before, left = verified_contents(read_regular(baseline, MAX_ARCHIVE))
    after, right = verified_contents(read_regular(candidate, MAX_ARCHIVE))
    result = compare(before, after)
    if result["outcome"] != "incomparable" and left is not None and right is not None:
        offset = None
        if left != right:
            offset = next((i for i, (a, b) in enumerate(zip(left, right)) if a != b),
                          min(len(left), len(right)))
        result["raw"] = {"sizes": [len(left), len(right)], "firstDifference": offset}
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", type=Path)
    parser.add_argument("--compare", metavar="CANDIDATE", type=Path,
                        help="compare a second verified archive against the first")
    args = parser.parse_args()
    try:
        if args.compare is not None:
            result = compare_archives(args.archive, args.compare)
            print(json.dumps(result, sort_keys=True))
            return 0 if result["outcome"] == "same_observations" else 1
        run = verify(read_regular(args.archive, MAX_ARCHIVE))
    except (OSError, ValueError, RecursionError):
        print(json.dumps({"outcome": "invalid_evidence"}))
        return 2
    print(json.dumps({"outcome": "consistent", "result": run["result"]}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
