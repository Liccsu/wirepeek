package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/harness"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Exercise the SDK and the real desktop request slot without opening the
// user's local listener. Only the WebView end of the exchange is simulated.
func connectViewClient(t *testing.T, ctx context.Context, server *mcp.Server) (*mcp.ClientSession, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() {
		b.Close()
		a.Close()
	})
	transport := func(c net.Conn) *mcp.IOTransport {
		return &mcp.IOTransport{Reader: io.NopCloser(c), Writer: c, MaxLineLength: harness.MaxMessage}
	}
	ss, err := server.Connect(ctx, transport(a), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, transport(b), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, b
}

type viewReply struct {
	result *mcp.CallToolResult
	err    error
}

func startViewCall(t *testing.T, ctx context.Context, tr *Terminal, cs *mcp.ClientSession, name string, args map[string]any) (*viewCommand, *pendingView, <-chan viewReply) {
	t.Helper()
	done := make(chan viewReply, 1)
	go func() {
		result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		done <- viewReply{result, err}
	}()
	d := tr.desktop
	for {
		d.mu.Lock()
		cmd, p := d.state.Command, d.pending
		d.mu.Unlock()
		if cmd != nil {
			return cmd, p, done
		}
		select {
		case r := <-done:
			t.Fatalf("%s returned before desktop dispatch: %+v %v", name, r.result, r.err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
}

func checkViewRead(t *testing.T, ctx context.Context, tr *Terminal, cs *mcp.ClientSession, stale uint64) {
	t.Helper()
	cmd, _, done := startViewCall(t, ctx, tr, cs, "get_view", map[string]any{})
	if cmd.ID == stale || cmd.Request != (harness.ViewRequest{}) || tr.PermitView(cmd.ID) {
		t.Fatal("invalid read command", cmd)
	}
	if stale != 0 {
		tr.ViewApplied(stale, harness.ViewState{Format: "hex"}, "")
	}
	want := harness.ViewState{Format: "ascii", LineID: 121, SendMode: "gbk", Ending: "crlf"}
	tr.ViewApplied(cmd.ID, want, "")
	r := <-done
	if r.err != nil || r.result == nil || r.result.IsError {
		t.Fatal("get_view", r.err, r.result)
	}
	raw, err := json.Marshal(r.result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var got harness.ViewState
	if err := json.Unmarshal(raw, &got); err != nil || got != want {
		t.Fatalf("get_view returned %s: %v", raw, err)
	}
}

func TestDesktopReadOnlyViewTools(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	d := &desktop{}
	d.session = &viewSession{desktop: d}
	tr := &Terminal{desktop: d}
	var calls atomic.Int32
	server := harness.New(harness.Options{
		Version: "test", ReadOnly: true,
		View: func(ctx context.Context, req harness.ViewRequest) (harness.ViewState, error) {
			calls.Add(1)
			return d.session.view(ctx, req)
		},
	})
	cs, _ := connectViewClient(t, ctx, server)
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tool := range list.Tools {
		switch tool.Name {
		case "get_view":
			found = tool.Annotations != nil && tool.Annotations.ReadOnlyHint
		case "set_view":
			t.Fatal("set_view advertised in read-only mode")
		}
	}
	if !found {
		t.Fatal("missing read-only get_view")
	}
	params := &mcp.CallToolParams{Name: "set_view", Arguments: map[string]any{"format": "hex", "ending": "raw"}}
	if r, err := cs.CallTool(ctx, params); err == nil && (r == nil || !r.IsError) {
		t.Fatal("set_view succeeded in read-only mode")
	}
	if calls.Load() != 0 {
		t.Fatal("set_view reached the desktop callback")
	}
	checkViewRead(t, ctx, tr, cs, 0)
	d.mu.Lock()
	defer d.mu.Unlock()
	if calls.Load() != 1 || d.sequence != 1 || d.pending != nil {
		t.Fatal("unexpected desktop dispatch", d.sequence)
	}
}

func TestDesktopViewClientCancellationAndReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	d := &desktop{}
	d.session = &viewSession{desktop: d, control: true}
	tr := &Terminal{desktop: d}
	server := harness.New(harness.Options{Version: "test", View: d.session.view})
	cs, conn := connectViewClient(t, ctx, server)
	for _, disconnect := range []bool{false, true} {
		call, stop := context.WithCancel(ctx)
		defer stop()
		cmd, p, done := startViewCall(t, call, tr, cs, "set_view", map[string]any{"format": "hex"})
		if cmd.Request.Format != "hex" {
			t.Fatal(cmd)
		}
		if disconnect {
			if !tr.PermitView(cmd.ID) {
				t.Fatal("missing permit")
			}
			// Break the stream without cancelling the client's call context.
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
		} else {
			stop()
		}
		// The SDK sends cancellation asynchronously. Wait for the desktop
		// callback itself, distinguishing cancellation from its 4 s timeout.
		select {
		case <-p.done:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if !errors.Is(p.err, context.Canceled) || strings.Contains(p.err.Error(), "outcome unknown") != disconnect {
			t.Fatalf("disconnect=%t: %v", disconnect, p.err)
		}
		if tr.PermitView(cmd.ID) || d.poll().Command != nil {
			t.Fatal("cancelled request retained authority")
		}
		if r := <-done; r.err == nil {
			t.Fatal("client call survived cancellation or disconnect", r.result)
		}
		if disconnect {
			cs, _ = connectViewClient(t, ctx, server)
		}
		checkViewRead(t, ctx, tr, cs, cmd.ID)
	}
}
