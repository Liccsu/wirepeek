#!/usr/bin/env python3
"""Exercise wirepeek over MCP stdio using a loopback device. Python 3.9+, no packages."""

import argparse
import hashlib
import io
import json
import os
import queue
import re
import shutil
import stat
import socket
import subprocess
import tempfile
import threading
import time
import zipfile
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from pathlib import Path


def check(ok, message):
    if not ok:
        raise RuntimeError(message)


class Client:
    """One outstanding request. stdout is reserved for line-delimited JSON-RPC."""

    def __init__(self, proc):
        self.proc = proc
        self.serial = 0
        self.inbox = queue.Queue(maxsize=8)
        threading.Thread(target=self.read, daemon=True).start()
        info = self.request("initialize", {
            "protocolVersion": "2025-11-25",
            "capabilities": {},
            "clientInfo": {"name": "wirepeek-loopback", "version": "1"},
        })
        check(info["serverInfo"]["name"] == "wirepeek" and "tools" in info["capabilities"], info)
        self.send({"method": "notifications/initialized"})

    def read(self):
        while True:
            line = self.proc.stdout.readline(4 << 20)
            self.inbox.put(line)
            if not line:
                return

    def send(self, body):
        msg = {"jsonrpc": "2.0", **body}
        self.proc.stdin.write(json.dumps(msg).encode("utf-8") + b"\n")
        self.proc.stdin.flush()

    def request(self, method, params):
        self.serial += 1
        self.send({"id": self.serial, "method": method, "params": params})
        deadline = time.monotonic() + 15
        while True:
            try:
                line = self.inbox.get(timeout=max(0, deadline - time.monotonic()))
            except queue.Empty:
                raise TimeoutError(f"{method} request {self.serial} timed out") from None
            check(line, f"wirepeek closed stdout during {method}")
            reply = json.loads(line)
            if "id" not in reply:
                continue  # Server notification
            check(reply["id"] == self.serial and "error" not in reply, reply)
            return reply["result"]

    def call(self, name, /, **arguments):
        reply = self.request("tools/call", {"name": name, "arguments": arguments})
        if reply.get("isError"):
            raise RuntimeError(f'{name}: {reply["content"][0]["text"]}')
        return reply["structuredContent"]


def file_stamp(info):
    check(stat.S_ISREG(info.st_mode), "expected a regular file")
    # CPython on Windows can return creation time for stat().st_ctime_ns
    # and metadata change time for fstat().st_ctime_ns. Compare like clocks.
    if os.name == "nt" and hasattr(info, "st_birthtime_ns"):
        identity_time = info.st_birthtime_ns
    else:
        identity_time = info.st_ctime_ns
    return info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns, identity_time


def executable_input(name):
    # Resolve once. Pass this same absolute path to Popen, even for PATH lookups.
    match = shutil.which(name)
    if not match:
        raise FileNotFoundError(name)
    exe = Path(match).resolve(strict=True)
    if os.name == "nt" and exe.suffix.lower() != ".exe":
        raise ValueError("expected an exe")
    info = exe.stat()
    stamp = file_stamp(info)
    digest = hashlib.sha256()
    with exe.open("rb") as f:
        check(file_stamp(os.fstat(f.fileno())) == stamp, "executable changed")
        remaining = info.st_size
        while remaining:
            chunk = f.read(min(remaining, 1 << 20))
            check(chunk, "executable truncated")
            digest.update(chunk)
            remaining -= len(chunk)
        check(file_stamp(os.fstat(f.fileno())) == stamp, "executable changed")
    return exe, stamp, digest.hexdigest()


@contextmanager
def session(command, progress, stamp, digest):
    primary = None
    try:
        check(file_stamp(Path(command[0]).stat()) == stamp, "executable changed before launch")
        with subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
            try:
                check(file_stamp(Path(command[0]).stat()) == stamp, "executable changed at launch")
                progress["executableSha256"] = digest
                yield Client(proc)
            except Exception as exc:
                primary = exc
                raise
            finally:
                try:
                    proc.stdin.close()
                finally:
                    try:
                        proc.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        proc.kill()
                        proc.wait()
                        raise
            check(proc.returncode == 0, f"wirepeek exit {proc.returncode}")
    except Exception as exc:
        if primary is not None and primary is not exc:
            progress["cleanupError"] = type(exc).__name__
            raise primary from None
        raise


def receive(peer, expected):
    data = bytearray()
    while len(data) < len(expected):
        chunk = peer.recv(len(expected) - len(data))
        check(chunk, f"device got EOF after {data!r}")
        data.extend(chunk)
    check(data == expected, f"device got {data!r}, expected {expected!r}")


def respond(peer, trace):
    receive(peer, b"status\r\n")
    reply = "READY 测试\n".encode()
    peer.sendall(reply[:7])  # Split a UTF-8 character.
    peer.sendall(reply[7:])
    receive(peer, bytes.fromhex("00 ff 01"))
    binary = bytes.fromhex("fe 0a 00 ff 0d 0a")
    peer.sendall(binary[:2])
    peer.sendall(binary[2:] + trace)
    return reply + binary + trace


# This is a fixed loopback run, not a general-purpose directory archiver.
LIMITS = {"rx.raw": 2 << 20, "rx.raw.wpidx": 1 << 20, "fault.json": 8 << 20}


def evidence_stamp(info):
    check(info.st_nlink == 1, "unexpected link count")
    check(not getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT, "reparse point")
    return file_stamp(info)


def read_evidence(root, name, optional=False):
    return read_evidence_file(root / name, LIMITS[name], optional)


def read_evidence_file(path, limit, optional=False):
    try:
        info = path.lstat()
    except FileNotFoundError:
        if optional:
            return None
        raise
    stamp = evidence_stamp(info)
    check(info.st_size <= limit, "oversized evidence")
    flags = getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
    with open(path, "rb", opener=lambda p, mode: os.open(p, mode | flags)) as f:
        check(evidence_stamp(os.fstat(f.fileno())) == stamp, "evidence replaced")
        data = f.read(info.st_size + 1)
        check(len(data) == info.st_size and evidence_stamp(os.fstat(f.fileno())) == stamp, "evidence changed")
    check(evidence_stamp(path.lstat()) == stamp, "evidence replaced")
    return data


def archive_run(root, result):
    # Only the local report carries the run directory. RAW and snapshot
    # contents are left intact and may themselves contain private data.
    run = {k: v for k, v in result.items() if k != "artifacts"}
    files = {}
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as archive:
        for name in LIMITS:
            verified = {"rx.raw": "sha256", "fault.json": "snapshotSha256"}.get(name)
            optional = verified is None or (result["result"] == "FAIL" and verified not in result)
            data = read_evidence(root, name, optional)
            if data is None:
                continue
            digest = hashlib.sha256(data).hexdigest()
            if name == "rx.raw" and "sha256" in result:
                check(digest == result["sha256"] and len(data) == result["rx"], "recording changed")
            if name == "fault.json" and "snapshotSha256" in result:
                check(digest == result["snapshotSha256"], "snapshot changed")
            files[name] = {"size": len(data), "sha256": digest}
            archive.writestr(name, data)
        manifest = {"schema": "wirepeek.loopback.v1", "run": run, "files": files}
        archive.writestr("manifest.json", json.dumps(manifest))
    # Validate all inputs before creating an output. Never replace a prior file.
    with (root / "evidence.zip").open("xb") as f:
        f.write(buf.getbuffer())


def snapshot_bytes(value):
    # Compare JSON types as well as values (in Python True == 1 == 1.0).
    return json.dumps(value, sort_keys=True, ensure_ascii=False, allow_nan=False,
                      separators=(",", ":")).encode()


def capture_window(call, fault):
    # get_capture has a byte budget even with the default 131-line limit.
    # Require forward progress and bound the whole snapshot across replies.
    capture_id, trigger = fault["id"], fault["triggerId"]
    check(type(capture_id) is int and 0 < capture_id < 2**53
          and type(trigger) is int and 100 < trigger < 2**53 - 30, "invalid capture IDs")
    lines = []
    budget = LIMITS["fault.json"]
    while len(lines) < 131:
        offset = len(lines)
        page = call("get_capture", id=capture_id, includeHex=True, offset=offset)
        check(type(page["capture"]) is dict, "invalid capture header")
        header = page["capture"].copy()
        chunk = header.pop("lines")
        check(type(page["total"]) is int and page["total"] == 131
              and type(chunk) is list and 0 < len(chunk) <= 131 - offset, "invalid capture page")
        end = offset + len(chunk)
        check(type(page["nextOffset"]) is int and page["nextOffset"] == end
              and page["more"] is (end < 131), "invalid capture offset")
        stamp = snapshot_bytes(header)
        if offset == 0:
            check(type(header["id"]) is int and header["id"] == capture_id
                  and type(header["triggerId"]) is int and header["triggerId"] == trigger,
                  "wrong capture")
            capture, first_stamp = header, stamp
            budget -= len(stamp)
        else:
            check(stamp == first_stamp, "capture changed between pages")
        for i, line in enumerate(chunk, offset):
            check(type(line) is dict and type(line["id"]) is int and line["id"] == trigger - 100 + i,
                  "unexpected capture line")
            check(all(type(v) in (str, int, bool) for v in line.values())
                  and type(line["continued"]) is bool
                  and type(line["text"]) is str and len(line["text"]) <= 4096, "invalid capture row")
            value = line["hex"]
            check(type(value) is str and 0 < len(value) <= 8192
                  and len(value) % 2 == 0 and re.fullmatch("[0-9A-Fa-f]+", value), "invalid capture hex")
        budget -= len(snapshot_bytes(chunk))
        check(budget >= 0, "oversized capture")
        lines.extend(chunk)
    capture["lines"] = lines
    return capture


def replay_capture(call, live_id):
    # Clearing the ring retains captures, including any later faults from
    # the same recording. Read the ordered high-water mark before import.
    call("clear_logs")
    index = call("list_captures")
    last = index["lastId"]
    captures = index["captures"]
    check(type(live_id) is int and type(last) is int and 0 < live_id <= last < 2**53,
          "invalid replay baseline")
    check(type(captures) is list and captures, "missing retained captures")
    ids = [c["id"] for c in captures]
    check(all(type(i) is int and 0 < i <= last for i in ids) and max(ids) == last,
          "inconsistent capture index")
    last_line = index["cursor"]["line"]
    check(type(last_line) is int and 0 < last_line < 2**53, "invalid replay cursor")
    call("open_log", name="rx.raw")
    replay = call("wait_for_capture", afterId=last, requireComplete=True)
    check(type(replay["id"]) is int and last < replay["id"] < 2**53, "invalid replay ID")
    # RAW has no receive clock. Line IDs continue across clear/import.
    check(replay["at"] == "" and type(replay["triggerId"]) is int
          and last_line < replay["triggerId"] < 2**53, "invalid replay source")
    check_complete_window(replay)
    return replay, last_line


def check_complete_window(window):
    check(window["rule"] == "HardFault" and window["complete"] is True
          and window.get("timed", False) is False and window.get("reason", "") == ""
          and window.get("beforeReason", "") == ""
          and type(window["before"]) is int and window["before"] == 100
          and type(window["after"]) is int and window["after"] == 30, "invalid capture window")


def relative_marker(row, center):
    marker = row.get("trigger", 0)
    check(type(marker) is int and 0 <= marker < 2**53, "invalid trigger marker")
    return marker - center if marker else None


def check_replay_content(live, replay, live_start, replay_start):
    # IDs continue across imports. Compare positions within the two streams,
    # not absolute IDs, clock fields or annotations referring to line IDs.
    check(live["triggerId"] - live_start == replay["triggerId"] - replay_start,
          "replay trigger moved")
    for window in (live, replay):
        check_complete_window(window)
        meta = window["metadata"]
        check(meta.get("receive_encoding", "") in ("", "utf-8")
              and meta.get("trigger_prefix_missing", "false") == "false", "invalid capture source")
        check(relative_marker(window["lines"][100], window["id"]) == 0, "wrong trigger marker")
    for i, (before, after) in enumerate(zip(live["lines"], replay["lines"])):
        for row in (before, after):
            gap = row.get("gap", 0)
            session = row.get("session", "")
            check(type(gap) is int and gap == 0 and type(session) is str and (i == 0 or not session),
                  "discontinuous window")
        check(after["time"] == "", "unexpected replay clock")
        check(before["hex"].lower() == after["hex"].lower()
              and before["continued"] is after["continued"] and before["text"] == after["text"]
              and relative_marker(before, live["id"]) == relative_marker(after, replay["id"]),
              "replay frame mismatch")
    check(replay["triggeredAt"] == "" and replay["metadata"]["transport"] == "file"
          and replay["metadata"]["endpoint"] == "rx.raw",
          "unexpected replay source")


def exercise(client, listener, root, progress):
    call = client.call
    progress["stage"] = "discovery"
    names = {t["name"] for t in client.request("tools/list", {})["tools"]}
    check({"connect", "send_and_wait", "wait_for_capture", "export_capture"} <= names, names)
    status = call("get_connection_status")
    check(status["status"]["state"] == "DISCONNECTED" and not status["desktop"], status)
    address = "127.0.0.1:" + str(listener.getsockname()[1])
    progress["stage"] = "settings"
    call("update_settings", highlights=["READY", "/HardFault/"])
    progress["stage"] = "record"
    call("start_recording", name="rx.raw")
    progress["stage"] = "connect"
    call("connect", kind="tcp-client", address=address)
    start = call("list_captures")
    baseline = start["lastId"]
    live_start = start["cursor"]["line"]
    check(type(live_start) is int and 0 <= live_start < 2**53, "invalid live cursor")
    peer, _ = listener.accept()
    with peer, ThreadPoolExecutor(max_workers=1) as pool:
        peer.settimeout(8)
        progress["stage"] = "baseline"
        old = b"READY stale\n"
        peer.sendall(old)
        call("wait_for_log", text="READY stale", completeOnly=True)
        progress["stage"] = "fixture"
        fixture = Path(__file__).with_name("uart-fault.txt")
        file_stamp(fixture.stat())
        with fixture.open("rb") as f:
            trace = f.read((1 << 20) + 1)
        check(0 < len(trace) <= 1 << 20, "invalid fixture size")
        progress["fixtureSha256"] = hashlib.sha256(trace).hexdigest()
        received = pool.submit(respond, peer, trace)
        progress["stage"] = "text_exchange"
        exchange = call("send_and_wait", data="status", mode="ascii", ending="crlf",
                        expect={"text": "READY", "completeOnly": True, "timeoutMs": 3000})
        check(exchange["match"]["line"]["text"] == "READY 测试", exchange)
        progress["stage"] = "binary_exchange"
        sent = call("send", data="00 ff 01", mode="hex", ending="raw")
        match = call("wait_for_log", text="FE 0A 00 FF", hex=True, cursor=sent["cursor"])
        check(match["matchedHex"] == "fe0a00ff", match)
        trailer = call("wait_for_log", text="0D 0A", hex=True, cursor=match["cursor"])
        check(trailer["line"]["id"] == match["line"]["id"], trailer)
        progress["stage"] = "capture"
        fault = call("wait_for_capture", afterId=baseline, rule="HardFault", requireComplete=True)
        check((fault["before"], fault["after"]) == (100, 30), fault)
        expected = old + received.result(timeout=5)
    progress["stage"] = "disconnect"
    closed = call("wait_for_state", state="DISCONNECTED")
    check(closed["status"]["error"], "missing TCP EOF")
    progress["stage"] = "verify_rx"
    recording = call("stop_recording")
    check(recording["bytes"] == len(expected) and not recording["dropped"], recording)
    check(read_evidence(root, "rx.raw") == expected, "RX file differs from wire data")
    progress.update(rx=len(expected), sha256=hashlib.sha256(expected).hexdigest())
    progress["stage"] = "verify_capture"
    capture = capture_window(call, fault)
    check(capture["metadata"]["transport"] == "tcp-client", capture["metadata"])
    evidence = call("get_evidence", id=fault["id"])["evidence"]
    check("0x08001234" in evidence, "missing PC")
    progress["stage"] = "export"
    call("export_capture", id=fault["id"], name="fault.json")
    snapshot = read_evidence(root, "fault.json")
    exported = json.loads(snapshot)
    check(snapshot_bytes(exported) == snapshot_bytes(capture), "exported snapshot mismatch")
    progress["snapshotSha256"] = hashlib.sha256(snapshot).hexdigest()
    progress["stage"] = "replay"
    replay, replay_start = replay_capture(call, fault["id"])
    check_replay_content(capture, capture_window(call, replay), live_start, replay_start)
    check(call("get_log_stats")["stats"]["droppedBytes"] == 0, "ingest loss")
    return {"result": "PASS", "tools": len(names), "trigger": fault["triggerId"],
            "lines": len(capture["lines"]), "artifacts": str(root)}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--wirepeek", default="wirepeek", help="wirepeek executable")
    parser.add_argument("--output", type=Path, help="parent directory for a new run directory")
    parser.add_argument("--archive", action="store_true",
                        help="include original, potentially sensitive evidence in a local ZIP")
    args = parser.parse_args()
    root = None
    progress = {"stage": "output"}
    try:
        if args.output:
            args.output.mkdir(parents=True, exist_ok=True)
        root = Path(tempfile.mkdtemp(prefix="wirepeek-", dir=args.output)).resolve()
        progress["stage"] = "listener"
        with socket.socket() as listener:
            listener.settimeout(8)
            listener.bind(("127.0.0.1", 0))
            listener.listen(1)
            progress["stage"] = "startup"
            exe, stamp, digest = executable_input(args.wirepeek)
            with session([str(exe), "mcp", "--root", str(root)], progress, stamp, digest) as client:
                result = exercise(client, listener, root, progress)
                progress["stage"] = "shutdown"
    except Exception as exc:
        # Replies and assertion messages can contain complete captures. Only
        # report our own phase and exception type, never the exception text.
        result = {"result": "FAIL", **progress, "error": type(exc).__name__,
                  "artifacts": str(root) if root is not None else None}

    if root is not None:
        for key in ("executableSha256", "fixtureSha256", "snapshotSha256", "rx", "sha256"):
            if key in progress:
                result[key] = progress[key]
        if args.archive:
            try:
                archive_run(root, result)
                result["archive"] = "evidence.zip"
            except (OSError, RuntimeError) as exc:
                if result["result"] == "PASS":
                    result.update(result="FAIL", stage="archive")
                result["archiveError"] = type(exc).__name__
        try:
            with (root / "result.json").open("x", encoding="utf-8") as report:
                print(json.dumps(result), file=report)
        except OSError as exc:
            # Never replace existing evidence or mask an earlier failure.
            if result["result"] == "PASS":
                result.update(result="FAIL", stage="report")
            result["reportError"] = type(exc).__name__
    print(json.dumps(result))
    return 0 if result["result"] == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
