package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fixture struct {
	t      *testing.T
	o      Options
	client *mcp.ClientSession
}

func options(t *testing.T) Options {
	t.Helper()
	e := engine.New()
	t.Cleanup(e.Close)
	example, err := os.ReadFile("../../examples/uart-fault.txt")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	p := workspace.Default()
	return Options{Engine: e, Root: t.TempDir(), Example: example, Version: "test",
		Settings: func() workspace.Settings { mu.Lock(); defer mu.Unlock(); return p },
		Edit: func(edit func(*workspace.Settings) error) (workspace.Settings, error) {
			mu.Lock()
			defer mu.Unlock()
			next := p
			if err := edit(&next); err != nil {
				return p, err
			}
			if err := next.Validate(); err != nil {
				return p, err
			}
			p = next
			return p, nil
		},
	}
}

func start(t *testing.T, o Options) fixture {
	t.Helper()
	server := New(o)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0"}, nil)
	a, b := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	ss, err := server.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ss.Close(); err != nil {
			t.Error(err)
		}
	})
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cs.Close(); err != nil {
			t.Error(err)
		}
	})
	return fixture{t, o, cs}
}

func (f fixture) invoke(name string, args fields) (fields, error) {
	if args == nil {
		args = fields{}
	}
	ctx, cancel := context.WithTimeout(f.t.Context(), 6*time.Second)
	defer cancel()
	r, err := f.client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, err
	}
	if r.IsError {
		return nil, fmt.Errorf("%s", r.Content[0].(*mcp.TextContent).Text)
	}
	raw, err := json.Marshal(r.StructuredContent)
	if err != nil {
		return nil, err
	}
	var result fields
	if err = json.Unmarshal(raw, &result); err != nil || result == nil {
		return nil, fmt.Errorf("invalid structured result %s: %v", raw, err)
	}
	return result, nil
}
func (f fixture) call(name string, args fields) fields {
	f.t.Helper()
	r, err := f.invoke(name, args)
	if err != nil {
		f.t.Fatalf("%s: %v", name, err)
	}
	return r
}
func (f fixture) fail(name string, args fields, sub string) {
	f.t.Helper()
	if _, err := f.invoke(name, args); err == nil || !strings.Contains(err.Error(), sub) {
		f.t.Fatalf("%s: got %v, want %q", name, err, sub)
	}
}

func TestReadOnlyCatalog(t *testing.T) {
	o := options(t)
	o.ReadOnly = true
	f := start(t, o)
	tools, err := f.client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) < 10 {
		t.Fatal("missing observation tools")
	}
	for _, tool := range tools.Tools {
		if !tool.Annotations.ReadOnlyHint {
			t.Fatalf("mutation %s in read-only catalog", tool.Name)
		}
	}
	for _, name := range []string{"connect", "send", "clear_logs", "open_example", "update_settings", "set_view", "export_capture"} {
		if _, err := f.invoke(name, nil); err == nil {
			t.Fatal("allowed", name)
		}
	}
	f.call("get_connection_status", nil)
}

func TestOfflineEvidence(t *testing.T) {
	f := start(t, options(t))
	tools, err := f.client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("tool count", len(tools.Tools))
	f.call("open_example", nil)
	c := f.call("wait_for_capture", fields{"rule": "HardFault", "requireComplete": true})
	if c["triggerId"] != float64(121) || c["after"] != float64(30) || c["before"] != float64(100) {
		t.Fatal(c)
	}
	r := f.call("get_capture", fields{"id": c["id"]})
	if r["total"] != float64(131) || r["more"] != false {
		t.Fatal(r["total"], r["more"])
	}
	ev := f.call("get_evidence", fields{"id": c["id"]})
	if !strings.Contains(ev["evidence"].(string), "0x08001234") {
		t.Fatal(ev)
	}
	m := f.call("search_logs", fields{"text": "hardfault", "limit": 1})
	if m["count"] != float64(1) {
		t.Fatal(m)
	}
	f.fail("open_example", nil, "BUFFER_NOT_EMPTY")
	f.fail("wait_for_capture", fields{"afterId": 1, "timeoutMs": 20}, "WAIT_TIMEOUT")
	f.call("clear_logs", nil)
	if v := f.call("list_captures", nil); v["lastId"] != float64(1) {
		t.Fatal(v)
	}
}

func TestWaitersCannotBlockControl(t *testing.T) {
	o := options(t)
	entered := make(chan struct{}, 5)
	o.Activity = func(tool string) {
		if tool == "wait_for_log" {
			entered <- struct{}{}
		}
	}
	f := start(t, o)
	mark := f.call("mark_log", nil)["cursor"]
	results := make(chan error, 4)
	for range 4 {
		go func() {
			_, err := f.invoke("wait_for_log", fields{"text": "not yet", "cursor": mark})
			results <- err
		}()
	}
	for range 4 {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("wait did not start")
		}
	}
	f.fail("wait_for_log", fields{"text": "queued"}, "MCP_BUSY")
	f.call("get_connection_status", nil)
	f.call("clear_logs", nil)
	for range 4 {
		if err := <-results; err == nil || !strings.Contains(err.Error(), "CURSOR_EXPIRED") {
			t.Fatal(err)
		}
	}
	f.call("open_example", nil)
	f.call("wait_for_log", fields{"text": "HardFault"})
}

func TestViewArgumentsAndSettings(t *testing.T) {
	o := options(t)
	o.View = func(_ context.Context, r ViewRequest) (ViewState, error) { return ViewState{Format: r.Format}, nil }
	f := start(t, o)
	f.fail("set_view", fields{"captureId": 1, "lineId": 1}, "choose one")
	f.fail("set_view", fields{"follow": true, "lineId": 1}, "pauses")
	f.fail("set_view", fields{"search": fields{"text": "0d", "hex": true}, "format": "ascii"}, "conflicts")
	f.fail("set_view", fields{"search": fields{"text": "0g", "hex": true}}, "HEX")
	f.call("set_view", fields{"sendMode": "gbk"})
	f.call("set_view", fields{"search": fields{"text": "debug", "exclude": true}})
	f.fail("set_view", fields{"search": fields{"text": "0A", "hex": true, "exclude": true}}, "HEX")
	f.fail("set_view", fields{"format": "gbk"}, "format")
	f.fail("set_view", fields{"sendMode": "bogus"}, "sendMode")
	f.fail("set_view", fields{"ending": "plain"}, "ending")
	view := f.call("set_view", fields{"search": fields{"text": "0a", "hex": true}})
	if view["format"] != "hex" {
		t.Fatal(view)
	}
	f.fail("update_settings", fields{"rules": []any{}, "restoreRules": true}, "choose")
	f.fail("update_settings", fields{"highlights": []string{"/[/"}}, "error parsing")
	f.fail("update_settings", fields{"rules": []fields{{"name": "fault", "pattern": "["}}}, "error parsing")
	f.call("update_settings", fields{"rules": []any{}, "timestamps": false})
	if len(o.Settings().Rules) != 0 || o.Settings().Timestamps {
		t.Fatal(o.Settings())
	}
	f.call("update_settings", fields{"restoreRules": true})
	if len(o.Settings().Rules) != 5 {
		t.Fatal("rules")
	}
}

func TestWaitDiscardsLateSuccess(t *testing.T) {
	s := service{Options: options(t)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got, err := s.wait(ctx, func(engine.View) (any, bool, error) {
		cancel()
		return "late", true, nil
	})
	if err != context.Canceled || got != nil {
		t.Fatal(got, err)
	}
}

func TestViewSearchSingleLine(t *testing.T) {
	o := options(t)
	var calls atomic.Int32
	o.View = func(_ context.Context, r ViewRequest) (ViewState, error) {
		calls.Add(1)
		if r.Search == nil {
			return ViewState{}, fmt.Errorf("missing search")
		}
		return ViewState{Format: r.Format, Filter: r.Search.Text}, nil
	}
	f := start(t, o)
	f.call("open_example", nil)
	f.call("wait_for_log", fields{"text": "5B\n69", "hex": true}) // "[i" in the example
	for _, search := range []fields{
		{"text": "Hard\nFault", "exclude": true},
		{"text": "Hard\rFault"},
		{"text": "^Hard\r\nFault$", "regex": true},
		{"text": "0D\n0A", "hex": true},
	} {
		f.fail("set_view", fields{"search": search, "ending": "lf"}, "single line")
		// Only the desktop's single-line control has this restriction.
		f.call("search_logs", search)
	}
	f.fail("set_view", fields{"search": fields{"text": strings.Repeat("中", 171)}}, "512")
	if calls.Load() != 0 {
		t.Fatal("invalid search reached the desktop")
	}
	for _, search := range []fields{
		{"text": `Hard\nFault`, "regex": true},
		{"text": `  Hard\rFault  `},
		{"text": "0D 0A", "hex": true},
		{"text": strings.Repeat("中", 170) + "ab"},
	} {
		view := f.call("set_view", fields{"search": search})
		if view["filter"] != search["text"] {
			t.Fatal(view)
		}
	}
}
