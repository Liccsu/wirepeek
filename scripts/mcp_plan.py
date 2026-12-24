#!/usr/bin/env python3
"""Validate a loopback plan, or explicitly run it against a private MCP process."""
import argparse
import hashlib
import json
import re
import socket
import sys
import tempfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from compare_runs import read_regular, unique

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "examples"))
from mcp_harness import check, executable_input, read_evidence, session


def load_plan(path):
    return parse_plan(read_regular(path, 64 << 10))


def parse_plan(data):
    plan = json.loads(data.decode("utf-8"), object_pairs_hook=unique)
    check(type(plan) is dict and plan.keys() == {"schema", "steps"} and
          plan["schema"] == "wirepeek.plan.v1", "schema")
    steps = plan["steps"]
    check(type(steps) is list and 1 <= len(steps) <= 16, "steps")
    required = {"send", "reply", "expect", "timeoutMs"}
    for step in steps:
        check(type(step) is dict and required <= step.keys() <= required | {"late"}, "fields")
        for key in ("send", "reply", "expect"):
            text = step[key]
            check(type(text) is str and text.strip() and text.isprintable() and
                  len(text.encode()) <= 240, "single printable line")
        check(type(step["timeoutMs"]) is int and 50 <= step["timeoutMs"] <= 5000, "timeout")
        check(type(step.get("late", False)) is bool, "late")
    return steps, hashlib.sha256(data).hexdigest()


def pattern(text):
    # Escape only Go regexp metacharacters. Even with every byte escaped
    # the two anchors and literal fit in the 512-byte MCP query budget.
    return dict(text="^" + re.sub(r"([\\.+*?()|\[\]{}^$])", r"\\\1", text) + "$",
                regex=True, case=True, completeOnly=True)


def summary(data):
    return dict(bytes=len(data), sha256=hashlib.sha256(data).hexdigest())


def exchange(call, pool, peer, tx, rx, step, row):
    cursor = call("mark_log")["cursor"]
    command = (step["send"] + "\n").encode()
    reply = (step["reply"] + "\n").encode()
    late = step.get("late", False)
    row.update(beforeLine=cursor["line"], timeoutMs=step["timeoutMs"])
    expect = dict(**pattern(step["expect"]), timeoutMs=step["timeoutMs"])
    # Only the worker makes an MCP request while the main thread plays
    # the peer. Never submit the command a second time, even on timeout.
    pending = pool.submit(call, "send_and_wait", mode="ascii", ending="lf", data=step["send"], expect=expect)
    observed = bytearray()
    while len(observed) < len(command):
        chunk = peer.recv(len(command) - len(observed))
        check(chunk, "unexpected EOF")
        tx.write(chunk)
        observed.extend(chunk)
    row["sentBytes"] = len(observed)
    check(observed == command, "unexpected command")
    if not late:
        peer.sendall(reply)
        rx.extend(reply)
    try:
        result = pending.result()
    except RuntimeError as exc:
        if not str(exc).startswith(f"send_and_wait: sent {len(command)} bytes, no retransmission: WAIT_TIMEOUT:"):
            raise
        row["result"] = "WAIT_TIMEOUT"
        if late:
            # Deliver only after the actual timeout. No sleeps or retries.
            peer.sendall(reply)
            rx.extend(reply)
        match = call("wait_for_log", cursor=cursor, timeoutMs=3000, **pattern(step["reply"]))
        line = match["line"]
        check(line["id"] == cursor["line"] + 1 and line["hex"] == reply.hex(), "missing response")
        row["lateLine" if late else "observedLine"] = line["id"]
        return False
    line = result["match"]["line"]
    check(not late and result["sent"]["bytes"] == len(command) and result["sent"]["cursor"] == cursor and
          line["id"] == cursor["line"] + 1 and line["hex"] == reply.hex() and
          line["text"] == step["expect"], "unexpected match")
    row.update(result="PASS", matchLine=line["id"])
    return True


def exercise(call, listener, root, steps, report):
    report["stage"] = "discovery"
    status = call("get_connection_status")
    check(not status["desktop"] and status["status"]["state"] == "DISCONNECTED", "not isolated")
    report["stage"] = "record"
    call("start_recording", name="rx.raw")
    report["stage"] = "connect"
    call("connect", kind="tcp-client", address=f"127.0.0.1:{listener.getsockname()[1]}")
    peer, _ = listener.accept()
    with peer, (root / "tx.raw").open("xb") as tx, ThreadPoolExecutor(max_workers=1) as pool:
        peer.settimeout(6)
        report["stage"] = "baseline"
        rx = bytearray(b"READY\n")
        peer.sendall(rx)
        old = call("wait_for_log", **pattern("READY"))["line"]
        check(old["id"] == 1 and old["hex"] == rx.hex(), "missing baseline")
        report["stage"] = "exchange"
        for i, step in enumerate(steps, 1):
            row = dict(step=i, result="ERROR")
            report["steps"].append(row)
            if not exchange(call, pool, peer, tx, rx, step, row):
                break
        report["stage"] = "disconnect"
        call("disconnect")
        # Keep a bounded prefix of any unexpected trailing bytes.
        remaining = 4096
        while remaining:
            extra = peer.recv(remaining)
            if not extra:
                break
            tx.write(extra)
            remaining -= len(extra)
        check(remaining == 4096, "unexpected extra write")
        report["peerEOF"] = True
    report["stage"] = "verify"
    recording = call("stop_recording")
    check(recording["bytes"] == len(rx) and not recording["dropped"] and not recording["error"] and
          read_evidence(root, "rx.raw") == rx, "recording mismatch")
    expected = b"".join((s["send"] + "\n").encode() for s in steps[:len(report["steps"])])
    check(read_regular(root / "tx.raw", 4096) == expected, "peer transcript mismatch")
    report.update(rx=summary(rx), tx=summary(expected), evidenceComplete=True)


def collect_partial(root, report):
    # Called only after the subprocess and its file handles have closed.
    partial = {}
    for key in ("rx", "tx"):
        try:
            data = read_evidence(root, "rx.raw") if key == "rx" else read_regular(root / "tx.raw", 8192)
            partial[key] = summary(data)
        except (OSError, RuntimeError, ValueError):
            continue
    if partial:
        report["partial"] = partial


def execute_plan(steps, digest, wirepeek, output_dir, *, plan_bytes=None):
    """Run a validated plan once. Return the actual new directory separately from report metadata."""
    report = dict(schema="wirepeek.plan-result.v1", result="FAIL", stage="output",
                  planSha256=digest, count=len(steps), steps=[], artifacts=None, peerEOF=False, evidenceComplete=False)
    root = None
    try:
        if output_dir:
            output_dir.mkdir(parents=True, exist_ok=True)
        root = Path(tempfile.mkdtemp(prefix="wirepeek-plan-", dir=output_dir)).resolve()
        report["artifacts"] = str(root)
        if plan_bytes is not None:
            # A retest keeps the exact verified input alongside the new evidence.
            with (root / "plan.json").open("xb") as saved:
                saved.write(plan_bytes)
        report["stage"] = "startup"
        exe, stamp, sha = executable_input(wirepeek)
        with socket.socket() as listener:
            listener.settimeout(6)
            listener.bind(("127.0.0.1", 0))
            listener.listen(1)
            with session([str(exe), "mcp", "--root", str(root)], report, stamp, sha) as client:
                try:
                    exercise(client.call, listener, root, steps, report)
                except Exception:
                    # The peer is already closed. Flush a started recording
                    # without masking the failing step or sending again.
                    if report["stage"] in ("connect", "baseline", "exchange", "disconnect"):
                        try:
                            client.call("stop_recording")
                        except Exception as exc:
                            report["stopError"] = type(exc).__name__
                    raise
                report["stage"] = "shutdown"
        if report["steps"][-1]["result"] == "WAIT_TIMEOUT":
            report["stage"] = "exchange"
        else:
            report.pop("stage")
            report["result"] = "PASS"
    except Exception as exc:
        report["error"] = type(exc).__name__
    if root:
        if not report["evidenceComplete"]:
            collect_partial(root, report)
        try:
            with (root / "result.json").open("x", encoding="utf-8") as output:
                print(json.dumps(report), file=output)
        except OSError as exc:
            if report["result"] == "PASS":
                report.update(result="FAIL", stage="report")
            report["reportError"] = type(exc).__name__
    return report, root


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("plan", type=Path)
    parser.add_argument("--execute", action="store_true")
    parser.add_argument("--wirepeek")
    parser.add_argument("--output", type=Path, help="parent of a fresh run directory")
    args = parser.parse_args()
    if args.execute and not args.wirepeek:
        parser.error("--execute requires --wirepeek")
    try:
        steps, digest = load_plan(args.plan)
    except (OSError, ValueError, RuntimeError):
        print(json.dumps(dict(result="INVALID", stage="plan")))
        return 2
    if not args.execute:
        print(json.dumps(dict(result="VALID", planSha256=digest, count=len(steps))))
        return 0

    report, _ = execute_plan(steps, digest, args.wirepeek, args.output)
    print(json.dumps(report))
    return 0 if report["result"] == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
