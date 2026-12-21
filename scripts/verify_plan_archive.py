#!/usr/bin/env python3
"""Verify a WirePeek failed-plan ZIP offline without extracting or executing it."""
import argparse
import json
from pathlib import Path

from compare_runs import MAX_REPORT, read_regular, require, unique
from mcp_plan import parse_plan, summary
from verify_evidence import members
from verify_plan import check_report

LIMITS = {"plan.json": 64 << 10, "result.json": MAX_REPORT, "manifest.json": MAX_REPORT,
          "tx.raw": 8192, "rx.raw": 2 << 20}
MAX_ARCHIVE = sum(LIMITS.values()) + 1024


def verify(data):
    files = members(data, LIMITS)
    require({"plan.json", "result.json"} <= files.keys())
    manifest = json.loads(files.pop("manifest.json").decode("utf-8"), object_pairs_hook=unique)
    require(type(manifest) is dict and manifest.keys() == {"schema", "outcome", "files"})
    require(manifest["schema"] == "wirepeek.plan-archive.v1")
    listed = manifest["files"]
    require(type(listed) is dict and listed.keys() == files.keys())
    for name, raw in files.items():
        item = listed[name]
        require(type(item) is dict and type(item.get("bytes")) is int and item == summary(raw))

    steps, digest = parse_plan(files["plan.json"])
    report = json.loads(files["result.json"].decode("utf-8"), object_pairs_hook=unique)
    expected = check_report(report, steps, digest)
    require(report["result"] == "FAIL" and report["artifacts"] == "")

    # Missing evidence must not hide a contradiction in the other direction.
    complete = expected is not None
    for key in ("tx", "rx"):
        raw = files.get(key + ".raw")
        if raw is None:
            complete = False
        elif expected is not None:
            require(raw == expected[key])
        else:
            require(summary(raw) == report.get("partial", {}).get(key))
    outcome = "consistent" if complete else "insufficient"
    require(manifest["outcome"] == outcome)
    return outcome


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("archive", type=Path)
    args = parser.parse_args()
    try:
        outcome = verify(read_regular(args.archive, MAX_ARCHIVE))
    except (OSError, ValueError, RuntimeError):
        print(json.dumps({"outcome": "invalid_evidence"}))
        return 2
    if outcome == "insufficient":
        print(json.dumps({"outcome": outcome}))
        return 1
    print(json.dumps({"outcome": outcome, "result": "FAIL"}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
