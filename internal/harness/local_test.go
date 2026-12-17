package harness

import (
	"context"
	"io"
	"os"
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
