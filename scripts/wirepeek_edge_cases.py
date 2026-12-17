#!/usr/bin/env python3
r"""WirePeek 黑盒回归，Python 3.9+，仅用标准库和 127.0.0.1。

python wirepeek_edge_cases.py --wirepeek .\bin\wirepeek.exe --rounds 20

启动独立 MCP 进程，不接管桌面，不访问串口。每项使用空的临时目录。
八组检查均有明确断言，任何回归均以非零状态退出。
返回码 0 = 硬性检查通过，1 = 有 FAIL，2 = 有 ERROR（环境或接口问题）。
"""
import argparse
import json
import queue
import socket
import subprocess
import tempfile
import threading
import time
from contextlib import contextmanager
from pathlib import Path


class ToolError(RuntimeError):
    pass


def require(result, message):
    if not result:
        raise RuntimeError(message)


@contextmanager
def client(exe):
    """单请求 MCP stdio。即使进程无响应也能在有限时间内退出。"""
    with tempfile.TemporaryDirectory(prefix="wirepeek-check-") as tmp:
        with subprocess.Popen([str(exe), "mcp", "--root", tmp], cwd=tmp,
                              stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
            inbox = queue.Queue()

            def read():
                for line in proc.stdout:
                    inbox.put(line)
                inbox.put(None)

            reader = threading.Thread(target=read, daemon=True)
            reader.start()
            num = 0

            def rpc(method, params=None, notify=False):
                nonlocal num
                num += 1
                msg = dict(jsonrpc="2.0", method=method, params=params or {})
                if not notify:
                    msg["id"] = num
                proc.stdin.write(json.dumps(msg).encode() + b"\n")
                proc.stdin.flush()
                if notify:
                    return
                deadline = time.monotonic() + 12
                while True:
                    try:
                        line = inbox.get(timeout=max(0, deadline - time.monotonic()))
                    except queue.Empty:
                        raise TimeoutError(method + " did not return in 12 s") from None
                    require(line, "MCP closed stdout")
                    data = json.loads(line)
                    if "id" not in data:
                        continue
                    require(data["id"] == num and "error" not in data, str(data)[:240])
                    return data["result"]

            def call(name, /, **kwargs):
                data = rpc("tools/call", {"name": name, "arguments": kwargs})
                if data.get("isError"):
                    raise ToolError(data["content"][0]["text"])
                return data["structuredContent"]

            try:
                info = rpc("initialize", dict(protocolVersion="2025-11-25", capabilities={},
                           clientInfo=dict(name="wirepeek-edge-check", version="1")))
                require(info["serverInfo"]["name"] == "wirepeek", "Unexpected MCP server")
                rpc("notifications/initialized", notify=True)
                yield call, Path(tmp)
            finally:
                proc.stdin.close()
                try:
                    proc.wait(timeout=4)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()
                    raise
                reader.join(timeout=2)
            require(proc.returncode == 0, f"MCP exit {proc.returncode}")


@contextmanager
def peer(call):
    with socket.socket() as host:
        host.settimeout(4)
        host.bind(("127.0.0.1", 0))
        host.listen(1)
        call("connect", kind="tcp-client", address=f"127.0.0.1:{host.getsockname()[1]}")
        conn, _ = host.accept()
        with conn:
            conn.settimeout(4)
            yield conn
        call("wait_for_state", state="DISCONNECTED", timeoutMs=3000)


def send_status(call, conn):
    sent = call("send", data="status", mode="ascii", ending="lf")
    buf = b""
    while len(buf) < 7:
        part = conn.recv(7 - len(buf))
        require(part, "Unexpected EOF before status command")
        buf += part
    require(buf == b"status\n", f"Unexpected command {buf!r}")
    return sent["cursor"]


def baseline(call, root, rounds):
    # 旧故障完整，当前命令只得到 READY。不能把旧故障判成本轮的新故障。
    stale = wrong = 0
    first = None
    with peer(call) as conn:
        for i in range(rounds):
            call("clear_logs")
            conn.sendall(b"boot\n" * 100 + b"HardFault previous\n" + b"x\n" * 30)
            old = call("wait_for_log", text="HardFault previous", completeOnly=True)["line"]
            mark = call("list_captures")["lastId"]
            stale += mark < old["trigger"]
            cursor = send_status(call, conn)
            conn.sendall(b"READY\n")
            call("wait_for_log", text="READY", completeOnly=True, cursor=cursor)
            try:
                fault = call("wait_for_capture", afterId=mark, requireComplete=True,
                             rule="HardFault", timeoutMs=350)
            except ToolError as err:
                if "WAIT_TIMEOUT" not in str(err):
                    raise
                continue
            require(fault["triggerId"] == old["id"], "Unexpected fault other than fixture")
            wrong += 1
            if first is None:
                first = dict(round=i + 1, lastId=mark, triggerId=fault["triggerId"],
                             txLine=cursor.get("line"), capture=fault["id"])
    return ("FAIL" if wrong or stale else "PASS"), dict(rounds=rounds, stale=stale,
                                                        wrong=wrong, first=first)


def cursor_utf8(call, root, rounds):
    with peer(call) as conn:
        conn.sendall(b"A" * 4094 + b"\xe4")
        call("wait_for_log", text="41 E4", hex=True)
        cursor = send_status(call, conn)
        conn.sendall(b"\xb8\xadREADY\n")
        visible = call("wait_for_log", text="READY", completeOnly=True)["line"]
        require(visible["text"].endswith("中READY"), "UTF-8 control failed")
        try:
            call("wait_for_log", text="READY", cursor=cursor, completeOnly=True, timeoutMs=1000)
        except ToolError as err:
            if not any(code in str(err) for code in ("CURSOR_EXPIRED", "WAIT_TIMEOUT")):
                raise
            return "FAIL", dict(cursor=cursor, line=visible["id"], error=str(err))
        return "PASS", dict(cursor=cursor, line=visible["id"])


def split_keyword(call, root, rounds):
    # 只有切分位置不同。两条逻辑行都含有一个完整的内置关键字。
    counts = {}
    for n in (4087, 4092):
        name = f"line{n}.log"
        (root / name).write_bytes(b"A" * n + b"HardFault\n")
        before = call("list_captures")["lastId"]
        call("open_log", name=name, replace=True)
        counts[n] = sum(c["id"] > before and c["rule"] == "HardFault"
                        for c in call("list_captures")["captures"])
    return ("PASS" if list(counts.values()) == [1, 1] else "FAIL"), counts


def noisy_rule(call, root, rounds):
    data = b"watchdog feed ok\n" * 4 + b"HardFault PC=deadbeef\n" + b"ok\n" * 31
    (root / "noise.log").write_bytes(data)
    call("open_log", name="noise.log")
    cap = call("list_captures")
    names = [c["rule"] for c in cap["captures"]]
    ok = names.count("HardFault") == names.count("Watchdog") == 1 and cap["suppressed"] == 3
    return ("PASS" if ok else "FAIL"), dict(
        rules=names, suppressed=cap["suppressed"])


def hex_search(call, root, rounds):
    (root / "data.bin").write_bytes(bytes.fromhex("AA 0A BB 0A"))
    call("open_log", name="data.bin")
    q = dict(text="AA 0A BB", hex=True)
    hit = call("wait_for_log", **q, timeoutMs=1000)["matchedHex"]
    require(hit.lower() == "aa0abb", "Hex control failed")
    count = call("search_logs", **q)["count"]
    return ("PASS" if count == 2 else "FAIL"), dict(wait=hit, search=count)


def raw_boundary(call, root, rounds):
    call("start_recording", name="sessions.raw")
    for data in (b"Hard", b"Fault\n"):
        with peer(call) as conn:
            conn.sendall(data)
            call("wait_for_log", text=data.decode().strip(), timeoutMs=2000)
    rec = call("stop_recording")
    raw = (root / "sessions.raw").read_bytes()
    require(rec["dropped"] == 0 and raw == b"HardFault\n", "RAW control failed")
    live = call("list_captures")
    opened = call("open_log", name="sessions.raw", replace=True)
    new = [c["rule"] for c in call("list_captures")["captures"] if c["id"] > live["lastId"]]
    indexed = (root / "sessions.raw.wpidx").is_file()
    ok = (indexed and not live["captures"] and not new
          and rec.get("index") == "sessions.raw.wpidx"
          and opened["status"].get("indexState") == "verified")
    return ("PASS" if ok else "FAIL"), dict(live=len(live["captures"]), replay=new,
                                             indexed=indexed, rawHex=raw.hex())


def no_lf(call, root, rounds):
    with peer(call) as conn:
        conn.sendall(b"HardFault PC=deadbeef")
        preview = call("wait_for_log", text="HardFault")["partial"]
        time.sleep(0.55)  # 仅测 550 ms 静默时的产品行为，不用于同步自动化基线。
        pending = len(call("list_captures")["captures"])
        deadline = time.monotonic() + 1
        rule = call("get_log_stats").get("partialRule")
        while not rule and time.monotonic() < deadline:
            time.sleep(0.025)
            rule = call("get_log_stats").get("partialRule")
        conn.sendall(b"\n")
        call("wait_for_capture", rule="HardFault", onTrigger=True, timeoutMs=1500)
    after = len(call("list_captures")["captures"])
    ok = preview and rule == "HardFault" and pending == 0 and after == 1
    return ("PASS" if ok else "FAIL"), dict(
        preview=preview, rule=rule, after550ms=pending, afterLF=after)


def offline_scope(call, root, rounds):
    # 10001 行仅 30 KB 左右。用短行隔离 10000 行阈值与 16 MiB 阈值。
    data = b"UNIQUE_BOOT_MARKER\n" + b"ok\n" * 9999 + b"UNIQUE_TAIL_MARKER\n"
    (root / "boot.log").write_bytes(data)
    call("open_log", name="boot.log")
    head = call("search_logs", text="UNIQUE_BOOT_MARKER")
    tail = call("search_logs", text="UNIQUE_TAIL_MARKER")
    stats = call("get_log_stats")["stats"]
    require(tail["count"] == 1, "Missing final control marker")
    ok = (head["count"] == 0 and head["oldest"] == 2 and head.get("scanned") == 10000
          and head.get("evicted") == stats["evicted"] == 1 and stats["droppedBytes"] == 0)
    return ("PASS" if ok else "FAIL"), dict(
        fileBytes=len(data), oldest=head["oldest"], headHits=head["count"], scanned=head.get("scanned"),
        tailHits=tail["count"], evicted=stats["evicted"], dropped=stats["droppedBytes"])


def main():
    p = argparse.ArgumentParser(description="WirePeek local MCP edge cases (no hardware)")
    p.add_argument("--wirepeek", type=Path, required=True, help="Path to wirepeek executable")
    p.add_argument("--rounds", type=int, default=20, help="Baseline race rounds (1..200)")
    a = p.parse_args()
    exe = a.wirepeek.expanduser().resolve()
    if not exe.is_file() or not 1 <= a.rounds <= 200:
        p.error("Check --wirepeek file and --rounds (1..200)")
    code = 0
    for fn in (baseline, cursor_utf8, split_keyword, noisy_rule, hex_search, raw_boundary, no_lf,
               offline_scope):
        try:
            with client(exe) as (call, root):
                status, detail = fn(call, root, a.rounds)
        except Exception as exc:
            status, detail = "ERROR", dict(type=type(exc).__name__, message=str(exc)[:300])
        print(status, fn.__name__, json.dumps(detail, ensure_ascii=True), flush=True)
        code = max(code, {"ERROR": 2, "FAIL": 1}.get(status, 0))
    return code


if __name__ == "__main__":
    raise SystemExit(main())
