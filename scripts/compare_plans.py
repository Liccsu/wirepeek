#!/usr/bin/env python3
"""Compare two independently verified WirePeek loopback plans offline."""
import argparse
import json
from itertools import zip_longest
from pathlib import Path

from verify_plan import verify


def compare(baseline, candidate):
    # A missing stream on one side must not hide corrupt evidence on the other.
    return compare_verified(verify(*baseline), verify(*candidate))


def compare_verified(left, right):
    """Compare validated reports, using None for incomplete evidence."""
    if left is None or right is None:
        return {"outcome": "insufficient"}
    if left["planSha256"] != right["planSha256"]:
        return {"outcome": "different_plan"}

    pairs = zip_longest(left["steps"], right["steps"])
    changed = next((i for i, (a, b) in enumerate(pairs, 1) if a != b), None)
    outcomes = {
        ("PASS", "PASS"): "same_observations",
        ("PASS", "FAIL"): "pass_to_fail",
        ("FAIL", "PASS"): "fail_to_pass",
        ("FAIL", "FAIL"): "both_failed",
    }
    # A shutdown or report failure need not change a single exchange.
    return {
        "outcome": outcomes[left["result"], right["result"]],
        "sameExecutable": left["executableSha256"] == right["executableSha256"],
        "firstChangedStep": changed,
        "stages": [left.get("stage"), right.get("stage")],
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("baseline", "candidate"):
        parser.add_argument(name, nargs=4, type=Path, help="plan.json result.json tx.raw rx.raw")
    args = parser.parse_args()
    try:
        result = compare(args.baseline, args.candidate)
    except (OSError, ValueError, RuntimeError):
        print(json.dumps({"outcome": "invalid_evidence"}))
        return 2
    print(json.dumps(result))
    return 0 if result["outcome"] == "same_observations" else 1


if __name__ == "__main__":
    raise SystemExit(main())
