#!/usr/bin/env python3
"""Compare two explicit WirePeek loopback result.json files offline. Python 3.9+."""

import argparse
import json
import os
import re
import stat
from pathlib import Path

MAX_REPORT = 64 << 10
STAGES = """
output listener startup discovery settings record connect baseline fixture text_exchange
binary_exchange capture disconnect verify_rx verify_capture export replay shutdown archive report
""".split()
HASHES = ("fixtureSha256", "executableSha256", "sha256", "snapshotSha256")
NUMBERS = ("rx", "trigger", "lines", "tools")
ERRORS = ("error", "cleanupError", "archiveError", "reportError")
ALLOWED = {"result", "stage", "artifacts", "archive", *HASHES, *NUMBERS, *ERRORS}


def require(condition):
    if not condition:
        raise ValueError("invalid loopback report")


def unique(pairs):
    data = dict(pairs)
    require(len(data) == len(pairs))
    return data


def validate(report):
    require(type(report) is dict and report.keys() <= ALLOWED)
    require(report.get("result") in ("PASS", "FAIL"))
    for field in HASHES:
        if field in report:
            require(type(report[field]) is str and re.fullmatch("[0-9a-f]{64}", report[field]))
    for field in NUMBERS:
        if field in report:
            require(type(report[field]) is int and 0 < report[field] < 2**53)
    require(("rx" in report) == ("sha256" in report))
    require(report.get("artifacts") is None or type(report["artifacts"]) is str)
    require("archive" not in report or report["archive"] == "evidence.zip")
    if report["result"] == "PASS":
        require(all(k in report for k in NUMBERS))
        require(not any(k in report for k in ("stage", *ERRORS)))
    else:
        require(type(report.get("stage")) is str and report["stage"] in STAGES)
        stage = report["stage"]
        require("archive" not in report or "archiveError" not in report)
        if stage in ("archive", "report"):
            require(stage + "Error" in report and "error" not in report)
        else:
            require("error" in report)
        # A verified fingerprint cannot predate the stage that obtained it.
        for key, earliest in [("executableSha256", "startup"), ("fixtureSha256", "fixture"),
                              ("sha256", "verify_capture"), ("snapshotSha256", "replay")]:
            if key in report:
                require(STAGES.index(stage) >= STAGES.index(earliest))
        for key in ERRORS:
            if key in report:
                require(type(report[key]) is str and re.fullmatch("[A-Za-z_][A-Za-z_0-9]{0,63}", report[key]))


def read_regular(path, limit):
    # Never open an embedded artifacts directory or run a reported executable.
    before = path.lstat()
    require(stat.S_ISREG(before.st_mode) and 0 < before.st_size <= limit)
    require(not getattr(before, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT)
    flags = getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
    with open(path, "rb", opener=lambda p, mode: os.open(p, mode | flags)) as file:
        opened = os.fstat(file.fileno())
        require(stat.S_ISREG(opened.st_mode) and os.path.samestat(before, opened))
        data = file.read(limit + 1)
        after = os.fstat(file.fileno())
    require(len(data) == before.st_size == after.st_size)
    require(before.st_mtime_ns == after.st_mtime_ns and os.path.samestat(path.lstat(), before))
    return data


def load_report(path):
    data = read_regular(path, MAX_REPORT)
    return json.loads(data.decode("utf-8"), object_pairs_hook=unique)


def compare(before, after):
    validate(before)
    validate(after)

    def same(key):
        if key in before and key in after:
            return before[key] == after[key]
        return None

    out = {"sameFixture": same("fixtureSha256"), "sameExecutable": same("executableSha256"),
           "results": [before["result"], after["result"]], "changes": {}}
    if out["sameFixture"] is not True or out["sameExecutable"] is None:
        out["outcome"] = "incomparable"
        out["reason"] = "different_fixture" if out["sameFixture"] is False else "missing_fingerprint"
        return out

    # Compare only categories. No external error strings go to stdout.
    out["changedErrors"] = [key for key in ERRORS if before.get(key) != after.get(key)]
    # The capture JSON includes host times and local endpoints. Its whole-file
    # hash verifies that export, but is not a stable behavioral observation.
    for key in (*NUMBERS, "sha256", "stage"):
        if before.get(key) != after.get(key):
            out["changes"][key] = [before.get(key), after.get(key)]
    if before["result"] != after["result"]:
        out["outcome"] = "pass_to_fail" if after["result"] == "FAIL" else "fail_to_pass"
    elif before["result"] == "FAIL":
        out["outcome"] = "both_failed"
    else:
        out["outcome"] = "changed_observations" if out["changes"] else "same_observations"
    return out


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("baseline", type=Path)
    parser.add_argument("candidate", type=Path)
    args = parser.parse_args()
    try:
        result = compare(load_report(args.baseline), load_report(args.candidate))
    except (OSError, ValueError, RecursionError):
        print(json.dumps({"outcome": "invalid_report"}))
        return 2
    print(json.dumps(result, sort_keys=True))
    return 0 if result["outcome"] == "same_observations" else 1


if __name__ == "__main__":
    raise SystemExit(main())
