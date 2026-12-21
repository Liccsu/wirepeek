#!/usr/bin/env python3
"""Archive a failed loopback plan offline. Only include explicitly supplied streams."""
import argparse
import json
import os
import tempfile
import unicodedata
import zipfile
from pathlib import Path

from compare_runs import MAX_REPORT, require, unique
from mcp_plan import parse_plan, summary
from mcp_harness import read_evidence_file
from verify_plan import check_report


def collect(plan, result, tx=None, rx=None):
    # Check and archive the same in-memory bytes. Never reopen a verified path.
    data = read_evidence_file(plan, 64 << 10)
    steps, digest = parse_plan(data)
    report = json.loads(read_evidence_file(result, MAX_REPORT).decode("utf-8"), object_pairs_hook=unique)
    expected = check_report(report, steps, digest)
    require(report["result"] == "FAIL")
    report["artifacts"] = ""
    files = {"plan.json": data, "result.json": json.dumps(report).encode()}
    complete = expected is not None
    for key, path, limit in (("tx", tx, 8192), ("rx", rx, 2 << 20)):
        if path is None:
            complete = False
            continue
        raw = read_evidence_file(path, 4096 if expected is not None else limit, optional=True)
        if raw is None:
            complete = False
            continue
        if expected is not None:
            require(raw == expected[key])
        else:
            # A failed recording may contain unexpected bytes. Keep them only
            # when the partial report binds this direction to those exact bytes.
            require(summary(raw) == report.get("partial", {}).get(key))
        files[key + ".raw"] = raw

    outcome = "consistent" if complete else "insufficient"
    manifest = dict(schema="wirepeek.plan-archive.v1", outcome=outcome,
                    files={name: summary(raw) for name, raw in files.items()})
    files["manifest.json"] = json.dumps(manifest).encode()
    return outcome, files


def publish(output, files):
    # Link only after a successful close. No overwrite or partial archive on
    # write failure, including when the destination is created concurrently.
    output = output.parent.resolve(strict=True) / output.name
    temp = tempfile.NamedTemporaryFile(dir=output.parent, delete=False)
    try:
        with temp, zipfile.ZipFile(temp, "w") as archive:
            for name, raw in files.items():
                archive.writestr(name, raw)
        os.link(temp.name, output)
    finally:
        os.unlink(temp.name)


def aliases_output(path, output):
    # Even a missing input must stay missing on case-insensitive volumes.
    def key(name):
        return unicodedata.normalize("NFD", name.rstrip(" .")).casefold()

    if key(path.name) != key(output.name):
        return False
    try:
        return path.parent.samefile(output.parent)
    except FileNotFoundError:
        return False


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("plan", type=Path)
    parser.add_argument("result", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--tx", type=Path)
    parser.add_argument("--rx", type=Path)
    args = parser.parse_args()
    try:
        for path in (args.tx, args.rx):
            if path is not None:
                require(not aliases_output(path, args.output))
        outcome, files = collect(args.plan, args.result, args.tx, args.rx)
    except (OSError, ValueError, RuntimeError):
        print(json.dumps({"outcome": "invalid_evidence"}))
        return 2
    try:
        publish(args.output, files)
    except (OSError, ValueError, RuntimeError):
        print(json.dumps({"outcome": "archive_error"}))
        return 3
    print(json.dumps({"outcome": outcome}))
    return 0 if outcome == "consistent" else 1


if __name__ == "__main__":
    raise SystemExit(main())
