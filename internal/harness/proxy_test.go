package harness

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Run the production stdio bridge in separate processes. Only the parent
// owns the local listener, the engine, the TCP connection and the recording.
func TestProxyReattach(t *testing.T) {
	if flag.NArg() == 2 && flag.Arg(0) == "wirepeek-test-proxy" {
		if err := Attach(t.Context(), flag.Arg(1)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		// Keep test runner output off the JSON-RPC stream.
		os.Exit(0)
	}

	testProxyHandover(t, t.TempDir(), killProxy)
}

func TestProxyReadOnly(t *testing.T) {
	// Keep subtest names out of the Unix socket path (sun_path is short on macOS).
	after, before := t.TempDir(), t.TempDir()
	t.Run("replyAfterListen", func(t *testing.T) { testProxyHandover(t, after, replyAfterListen) })
	t.Run("replyBeforeListen", func(t *testing.T) { testProxyHandover(t, before, replyBeforeListen) })
}

type proxyInterruption int

const (
	killProxy proxyInterruption = iota
	replyAfterListen
	replyBeforeListen
)

func testProxyHandover(t *testing.T, dir string, scenario proxyInterruption) {
	t.Helper()
	revoke := scenario != killProxy
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	o := options(t)
	h, err := Listen(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if h != nil {
			if err := h.Close(); err != nil {
				t.Error(err)
			}
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	proxy := func() (fixture, *os.Process) {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestProxyReattach$", "--", "wirepeek-test-proxy", dir)
		cmd.Stderr = os.Stderr
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		return fixture{t, o, cs}, cmd.Process
	}
	waitDetached := func() {
		t.Helper()
		for h.Status().Attached && ctx.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		if ctx.Err() != nil || h.Status().Attached {
			t.Fatal("proxy failed to release desktop")
		}
	}

	closeProxy := func(f fixture) {
		t.Helper()
		if err := f.client.Close(); err != nil {
			t.Fatal("stdio shutdown", err)
		}
		waitDetached()
	}

	first, _ := proxy()
	l := listen(t)
	first.call("start_recording", fields{"name": "rx.raw"})
	first.call("connect", fields{"kind": "tcp-client", "address": l.Addr().String()})
	peer := accept(t, l)
	if err := peer.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	write := func(data string) {
		t.Helper()
		if n, err := io.WriteString(peer, data); err != nil || n != len(data) {
			t.Fatal("loopback write", n, err)
		}
	}
	const before, between, after = "BEFORE\n", "\x00\xff\nHard", "Fault\n"
	write(before)
	first.call("wait_for_log", fields{"text": "BEFORE", "completeOnly": true})
	cursor, ok := first.call("mark_log", nil)["cursor"].(fields)
	if !ok || cursor["line"] != float64(1) || cursor["partialBytes"] != float64(0) {
		t.Fatal("unexpected starting cursor", cursor)
	}
	closeProxy(first)

	// Require the desktop to process the partial line before the next proxy
	// starts. Merely buffering bytes in the OS socket would not prove this.
	write(between)
	match, err := o.Engine.WaitForLog(ctx, engine.Query{Text: "Hard"}, nil, false)
	if err != nil || !match.Partial || match.Line.Text != "Hard" || h.Status().Attached {
		t.Fatal("desktop did not receive while detached", match, err)
	}
	second, process := proxy()
	hit := second.call("wait_for_log", fields{"cursor": cursor, "text": "00 ff 0a 48 61 72 64", "hex": true})
	if hit["matchedHex"] != "00ff0a48617264" {
		t.Fatal("lost detached bytes", hit)
	}
	second.call("send", fields{"mode": "ascii", "data": "PING", "ending": "lf"})
	var wire [5]byte
	if _, err := io.ReadFull(peer, wire[:]); err != nil || string(wire[:]) != "PING\n" {
		t.Fatal("original peer did not receive PING", wire, err)
	}
	write(after)
	fault := second.call("wait_for_capture", fields{"rule": "HardFault", "onTrigger": true})
	if fault["triggerId"] != float64(3) || fault["before"] != float64(2) {
		t.Fatal("lost trigger context", fault)
	}
	const want = before + between + after
	if !revoke {
		record := second.call("stop_recording", nil)
		raw, err := os.ReadFile(filepath.Join(o.Root, "rx.raw"))
		if err != nil || string(raw) != want || record["bytes"] != float64(len(want)) || record["dropped"] != float64(0) {
			t.Fatalf("recording %x: %v %v", raw, record, err)
		}
	}

	// Interrupt the wait only after observing the complete command on
	// the wire. Do not send a reply or cancel the client's call beforehand.
	mark, ok := second.call("mark_log", nil)["cursor"].(fields)
	if !ok || mark["line"] != float64(3) {
		t.Fatal("missing pre-command cursor", mark)
	}
	done := make(chan error, 1)
	go func() {
		_, err := second.client.CallTool(ctx, &mcp.CallToolParams{Name: "send_and_wait", Arguments: fields{
			"mode": "ascii", "data": "ONCE", "ending": "lf",
			"expect": fields{"text": "LATE", "completeOnly": true, "timeoutMs": 60000},
		}})
		done <- err
	}()
	if _, err := io.ReadFull(peer, wire[:]); err != nil || string(wire[:]) != "ONCE\n" {
		t.Fatal("missing command before interruption", wire, err)
	}
	if revoke {
		err = h.Close()
		h = nil
		if err != nil {
			t.Fatal(err)
		}
	} else if err := process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || ctx.Err() != nil {
		t.Fatal("expected lost reply before test timeout", err, ctx.Err())
	}
	const late = "LATE\n"
	if scenario == replyBeforeListen {
		// A successful socket write alone would not prove that the engine
		// consumed this complete line while sharing was off.
		write(late)
		seen, err := o.Engine.WaitForLog(ctx, engine.Query{Text: "LATE"}, nil, true)
		if err != nil || seen.Partial || seen.Line.ID != 4 || seen.Line.Hex != "4c4154450a" {
			t.Fatal("missing late reply before read-only listen", seen, err)
		}
	}
	if revoke {
		o.ReadOnly = true
		h, err = Listen(dir, o)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		waitDetached()
	}
	if scenario != replyBeforeListen {
		write(late)
	}
	third, _ := proxy()
	reply := third.call("wait_for_log", fields{"cursor": mark, "text": "LATE", "completeOnly": true})
	line, ok := reply["line"].(fields)
	if !ok || line["id"] != float64(4) || line["hex"] != "4c4154450a" {
		t.Fatal("lost late reply", reply)
	}
	if revoke {
		// A healthy read before and after the rejected writes rules out
		// losing the new transport as the reason for rejection.
		if _, err := second.invoke("mark_log", nil); err == nil {
			t.Fatal("old proxy survived permission change")
		}
		if _, err := third.invoke("send", fields{"mode": "ascii", "data": "WRITE", "ending": "lf"}); err == nil {
			t.Fatal("read-only proxy accepted send")
		}
		if _, err := third.invoke("send_and_wait", fields{
			"mode": "ascii", "data": "WAIT", "ending": "lf",
			"expect": fields{"text": "ACK", "timeoutMs": 500},
		}); err == nil {
			t.Fatal("read-only proxy accepted send_and_wait")
		}
		if _, err := third.invoke("stop_recording", nil); err == nil {
			t.Fatal("read-only proxy stopped recording")
		}
		if st := h.Status(); !st.Attached || st.Mode != ReadOnly || st.Calls != 1 || st.LastTool != "wait_for_log" {
			t.Fatal("unexpected read-only activity", st)
		}
		third.call("mark_log", nil)
		// Only the desktop may close the TCP session. Even a failed
		// send_and_wait could have written bytes before timing out.
		o.Engine.Disconnect()
		var extra [1]byte
		if n, err := peer.Read(extra[:]); n != 0 || err != io.EOF {
			t.Fatalf("expected EOF after ONCE, got %x %v", extra[:n], err)
		}
		if !o.Engine.Poll(0).Recording.Active {
			t.Fatal("recording stopped before desktop flush")
		}
		record := o.Engine.StopRecording()
		raw, err := os.ReadFile(filepath.Join(o.Root, "rx.raw"))
		if err != nil || string(raw) != want+late || record.Active || record.Error != "" || record.Bytes != uint64(len(want+late)) || record.Dropped != 0 {
			t.Fatalf("recording after read-only switch: %d bytes, dropped %d, error %q, read error %v", record.Bytes, record.Dropped, record.Error, err)
		}
		closeProxy(third)
		return
	}

	// A distinct final command and EOF bound the no-replay assertion.
	third.call("send", fields{"mode": "ascii", "data": "DONE", "ending": "lf"})
	third.call("disconnect", nil)
	tail, err := io.ReadAll(io.LimitReader(peer, 6))
	if err != nil || string(tail) != "DONE\n" {
		t.Fatalf("unexpected bytes after proxy interruption: %q %v", tail, err)
	}
	closeProxy(third)
}
