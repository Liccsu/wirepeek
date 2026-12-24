#!/usr/bin/env python3
"""Preview a failed-plan archive, compare a saved run, or explicitly retest on loopback."""
import argparse
import hashlib
import json
from pathlib import Path

from compare_plans import compare_verified
from compare_runs import read_regular, require
from mcp_plan import execute_plan, parse_plan
from verify_plan import verify_run
from verify_plan_archive import MAX_ARCHIVE, verified_plan


def retest(args):
    data = read_regular(args.archive, MAX_ARCHIVE)
    plan, baseline = verified_plan(data)
    steps, digest = parse_plan(plan)
    if args.compare:
        # The candidate must match the archived plan, including whitespace.
        # Even a partial baseline must not hide a contradictory candidate.
        candidate = verify_run(steps, digest, *args.compare)
        return compare_verified(baseline, candidate)
    if baseline is None:
        return {"outcome": "insufficient"}

    info = dict(archiveSha256=hashlib.sha256(data).hexdigest(), planSha256=digest, count=len(steps))
    if not args.execute:
        return dict(info, outcome="ready", baselineStage=baseline["stage"])

    # Archive members never supply a path, endpoint or executable. Do not
    # reopen the ZIP between validation and the single isolated run.
    report, root = execute_plan(steps, digest, args.wirepeek, args.output, plan_bytes=plan)
    info["artifacts"] = str(root) if root is not None else None
    if root is None or "reportError" in report or not report["evidenceComplete"]:
        return dict(info, outcome="insufficient", candidateStage=report["stage"])
    try:
        require(read_regular(root / "plan.json", 64 << 10) == plan)
        candidate = verify_run(steps, digest, root / "result.json", root / "tx.raw", root / "rx.raw")
        if candidate is not None:
            require(candidate == report)
    except (OSError, ValueError, RuntimeError):
        return dict(info, outcome="invalid_evidence")
    return dict(info, **compare_verified(baseline, candidate))


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("archive", type=Path)
    action = parser.add_mutually_exclusive_group()
    action.add_argument("--compare", nargs=3, type=Path, metavar=("RESULT", "TX", "RX"),
                        help="only compare an existing run of this exact plan")
    action.add_argument("--execute", action="store_true", help="run once on a private loopback connection")
    parser.add_argument("--wirepeek", help="trusted WirePeek executable for --execute")
    parser.add_argument("--output", type=Path, help="parent of a fresh retest directory")
    args = parser.parse_args()
    if args.execute and not args.wirepeek:
        parser.error("--execute requires --wirepeek")
    if not args.execute and (args.wirepeek is not None or args.output is not None):
        parser.error("--wirepeek and --output require --execute")
    try:
        result = retest(args)
    except (OSError, ValueError, RuntimeError):
        result = {"outcome": "invalid_evidence"}
    print(json.dumps(result))
    return {"ready": 0, "fail_to_pass": 0, "invalid_evidence": 2}.get(result["outcome"], 1)


if __name__ == "__main__":
    raise SystemExit(main())
