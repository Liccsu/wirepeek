#!/usr/bin/env python3
"""Check a loopback plan, result and both transcripts offline. Never launch a program."""
import argparse
import json
import re
from pathlib import Path

from compare_runs import load_report, read_regular, require
from mcp_plan import load_plan, summary

BASE = {"schema", "result", "count", "steps", "planSha256", "artifacts", "peerEOF", "evidenceComplete"}
ERRORS = {"error", "reportError", "stopError", "cleanupError"}
STAGES = {"output", "startup", "discovery", "record", "connect", "baseline", "exchange", "disconnect", "verify"}
DIRECTIONS = {"tx", "rx"}


def check_digest(value):
    require(type(value) is str and re.fullmatch("[0-9a-f]{64}", value))


def check_rows(steps, rows, finished):
    require(type(rows) is list and len(rows) <= len(steps))
    tx, rx = bytearray(), bytearray(b"READY\n")
    for i, (step, row) in enumerate(zip(steps, rows), 1):
        require(type(row) is dict and row.get("step") == i)
        require(all(type(value) is int for key, value in row.items() if key != "result"))
        command = (step["send"] + "\n").encode()
        tx.extend(command)
        rx.extend((step["reply"] + "\n").encode())
        state = row.get("result")
        late = step.get("late", False)
        expected = dict(step=i, result=state, beforeLine=i, timeoutMs=step["timeoutMs"], sentBytes=len(command))
        if state == "PASS":
            require(not late and step["reply"] == step["expect"])
            expected["matchLine"] = i + 1
        else:
            require(i == len(rows))  # No later step after a failed exchange.
            if state == "WAIT_TIMEOUT":
                field = "lateLine" if late else "observedLine"
                if finished or field in row:
                    expected[field] = i + 1
            else:
                require(state == "ERROR" and not finished)
                # Marking the cursor or receiving the command can fail.
                if "sentBytes" not in row:
                    expected.pop("sentBytes")
                    if "beforeLine" not in row:
                        expected.pop("beforeLine")
                        expected.pop("timeoutMs")
        require(row == expected)
    return {"tx": bytes(tx), "rx": bytes(rx)}


def check_report(report, steps, digest):
    require(type(report) is dict and BASE <= report.keys())
    require(report["schema"] == "wirepeek.plan-result.v1" and report["planSha256"] == digest)
    require(type(report["count"]) is int and report["count"] == len(steps))
    complete = report["evidenceComplete"]
    require(type(complete) is bool and type(report["peerEOF"]) is bool)
    stage = report.get("stage")
    if "stage" in report:
        require(type(stage) is str)
    for field in ERRORS & report.keys():
        value = report[field]
        require(type(value) is str and re.fullmatch("[A-Za-z_][A-Za-z_0-9]{0,63}", value))
    if "executableSha256" in report or stage not in ("output", "startup"):
        check_digest(report.get("executableSha256"))
    # This field is informational. Never join a file name to the reported path.
    require(type(report["artifacts"]) is str or stage == "output" and report["artifacts"] is None)
    rows = report["steps"]
    finished = complete or stage in ("disconnect", "verify")
    streams = check_rows(steps, rows, finished)
    timed_out = bool(rows) and rows[-1]["result"] == "WAIT_TIMEOUT"
    if finished:
        require(timed_out or len(rows) == len(steps))
    if not complete:
        require(report.keys() <= BASE | ERRORS | {"stage", "executableSha256", "partial"})
        require(report["result"] == "FAIL" and stage in STAGES and "error" in report)
        # The peer can reach EOF before closing tx.raw fails. Verification
        # starts only after a clean EOF and successful descriptor close.
        if stage != "disconnect":
            require(report["peerEOF"] == (stage == "verify"))
        require(not rows or stage in {"exchange", "disconnect", "verify"})
        partial = report.get("partial", {})
        require(type(partial) is dict and partial.keys() <= DIRECTIONS)
        for key, item in partial.items():
            require(type(item) is dict and item.keys() == {"bytes", "sha256"})
            require(type(item["bytes"]) is int and 0 <= item["bytes"] <= (8192 if key == "tx" else 2 << 20))
            check_digest(item["sha256"])
        return None

    require(report["peerEOF"])
    fields = BASE | DIRECTIONS | {"executableSha256"}
    if report["result"] == "PASS":
        require(not timed_out)
    else:
        require(report["result"] == "FAIL")
        fields.add("stage")
        if "reportError" in report:
            fields.add("reportError")
        if stage == "shutdown":
            fields.add("error")
        elif timed_out:
            require(stage == "exchange")
        else:
            require(stage == "report" and "reportError" in report)
    require(report.keys() == fields)
    for key, raw in streams.items():
        item = report[key]
        require(type(item) is dict and type(item.get("bytes")) is int and item == summary(raw))
    return streams


def verify(plan, result, tx, rx):
    steps, digest = load_plan(plan)
    return verify_run(steps, digest, result, tx, rx)


def verify_run(steps, digest, result, tx, rx):
    report = load_report(result)
    expected = check_report(report, steps, digest)
    if expected is None:
        return None
    missing = False
    for name, path in (("tx", tx), ("rx", rx)):
        try:
            raw = read_regular(path, 4096)
        except FileNotFoundError:
            missing = True
            continue
        # Compare all bytes even if the supplied report and file agree.
        require(raw == expected[name])
    return None if missing else report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("plan", "result", "tx", "rx"):
        parser.add_argument(name, type=Path)
    args = parser.parse_args()
    try:
        report = verify(args.plan, args.result, args.tx, args.rx)
    except (OSError, ValueError, RuntimeError):
        print(json.dumps({"outcome": "invalid_evidence"}))
        return 2
    if report is None:
        print(json.dumps({"outcome": "insufficient"}))
        return 1
    print(json.dumps({"outcome": "consistent", "result": report["result"], "steps": len(report["steps"])}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
