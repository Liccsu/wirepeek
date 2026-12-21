package harness

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLocalOwnerLifecycle(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	o := options(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	h, err := Listen(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			if err := h.Close(); err != nil {
				t.Error(err)
			}
		}
	}()
	if other, err := Listen(dir, o); err == nil {
		other.Close()
		t.Fatal("two desktops listening")
	}
	conn, err := attach(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.IOTransport{Reader: io.NopCloser(conn), Writer: conn}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if c, err := attach(ctx, dir); err == nil || !strings.Contains(err.Error(), "MCP_BUSY") {
		if c != nil {
			c.Close()
		}
		t.Fatalf("second client: %v", err)
	}
	f := fixture{t, o, cs}
	f.call("open_example", nil)
	if st := h.Status(); !st.Attached || st.Calls != 1 || st.LastTool != "open_example" || st.Error != "" {
		t.Fatal(st)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.invoke("wait_for_log", fields{"text": "never match", "timeoutMs": 120000})
		done <- err
	}()
	for h.Status().Calls < 2 && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	closed = true
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("wait survived revocation")
	}
	if c, err := attach(ctx, dir); err == nil {
		c.Close()
		t.Fatal("unauthorized")
	}
	if _, err := o.Engine.Capture(1); err != nil {
		t.Fatal("desktop capture lost", err)
	}
	next, err := Listen(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}

// Drive the local handshake and the SDK over a private socket or named pipe.
// No client shares the user's normal desktop endpoint.
func TestLocalReattach(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	o := options(t)
	entered := make(chan context.Context, 1)
	o.View = func(call context.Context, in ViewRequest) (ViewState, error) {
		if in == (ViewRequest{}) {
			return ViewState{Format: "ascii", LineID: 121}, nil
		}
		select {
		case entered <- call:
		case <-ctx.Done():
			return ViewState{}, ctx.Err()
		}
		select {
		case <-call.Done():
			return ViewState{}, call.Err()
		case <-ctx.Done():
			return ViewState{}, ctx.Err()
		}
	}
	connect := func(opts Options) (fixture, net.Conn) {
		t.Helper()
		c, err := attach(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		cs, err := client.Connect(ctx, &mcp.IOTransport{Reader: io.NopCloser(c), Writer: c}, nil)
		if err != nil {
			c.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		return fixture{t, opts, cs}, c
	}
	// Wait for a live handler, not just the connection's Attached flag.
	begin := func(f fixture) func() {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			_, err := f.client.CallTool(ctx, &mcp.CallToolParams{Name: "set_view", Arguments: fields{"format": "hex"}})
			done <- err
		}()
		var call context.Context
		select {
		case call = <-entered:
		case err := <-done:
			t.Fatal("set_view returned before dispatch", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return func() {
			t.Helper()
			select {
			case <-call.Done():
				if !errors.Is(call.Err(), context.Canceled) {
					t.Fatal(call.Err())
				}
			case <-ctx.Done():
				t.Fatal("handler not cancelled")
			}
			if err := <-done; err == nil || ctx.Err() != nil {
				t.Fatal("expected transport failure before test timeout", err, ctx.Err())
			}
		}
	}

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
	first, conn := connect(o)
	first.call("open_example", nil)
	request := fields{"id": 1, "includeHex": true}
	before := first.call("get_capture", request)
	if before["total"] != float64(131) || before["more"] != false {
		t.Fatal("incomplete example capture")
	}
	check := begin(first)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	check()
	for h.Status().Attached && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if st := h.Status(); st.Attached || st.Mode != Control || st.LastTool != "set_view" {
		t.Fatal("owner not released", st)
	}
	second, _ := connect(o)
	if second.call("get_view", nil)["lineId"] != float64(121) {
		t.Fatal("reconnected client cannot read the view")
	}
	check = begin(second)
	err = h.Close()
	h = nil
	if err != nil {
		t.Fatal(err)
	}
	check()

	o.ReadOnly = true
	h, err = Listen(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	reader, _ := connect(o)
	if _, err := second.invoke("get_view", nil); err == nil {
		t.Fatal("old owner survived mode change")
	}
	if _, err := reader.invoke("set_view", fields{"format": "hex"}); err == nil {
		t.Fatal("read-only listener accepted a write")
	}
	if st := h.Status(); !st.Attached || st.Mode != ReadOnly || st.Calls != 0 {
		t.Fatal("unexpected activity on replacement listener", st)
	}
	if reader.call("get_view", nil)["lineId"] != float64(121) {
		t.Fatal("read-only view missing")
	}
	if after := reader.call("get_capture", request); !reflect.DeepEqual(before, after) {
		t.Fatal("desktop capture changed across reattach or mode change")
	}
}
