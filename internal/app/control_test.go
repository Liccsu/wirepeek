package app

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/harness"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/workspace"
)

// MyGo uses JSON v2 for Poll. The WebView distinguishes a read from a
// mutation by checking for keys in request, including explicit false values.
func TestDesktopViewCommandJSON(t *testing.T) {
	off := false
	for _, tc := range []struct {
		in   harness.ViewRequest
		want string
	}{
		{harness.ViewRequest{}, `{}`},
		{harness.ViewRequest{Follow: &off}, `{"follow":false}`},
		{harness.ViewRequest{Inspector: &off}, `{"inspector":false}`},
		{harness.ViewRequest{Connections: &off}, `{"connections":false}`},
		{harness.ViewRequest{CaptureID: 2}, `{"captureId":2}`},
		{harness.ViewRequest{LineID: 121}, `{"lineId":121}`},
	} {
		got, err := json.Marshal(tc.in)
		if err != nil || string(got) != tc.want {
			t.Errorf("desktop request = %s, want %s (%v)", got, tc.want, err)
		}
	}
}

func TestMCPModesAndRoot(t *testing.T) {
	for _, args := range [][]string{nil, {"--native-flag"}} {
		d, err := desktopFlags(args)
		if err != nil || d.mode != harness.Off {
			t.Fatal(d, err)
		}
	}
	d, err := desktopFlags([]string{"--mcp=control", "--mcp-root", "runs"})
	if err != nil || d.mode != harness.Control || d.root != "runs" {
		t.Fatal(d, err)
	}
	if _, err := desktopFlags([]string{"--mcp=unknown"}); err == nil {
		t.Fatal("bad mode accepted")
	}
	if err := Run([]string{"mcp", "--attach", "--root", "runs"}, Assets{}); err == nil || !strings.Contains(err.Error(), "--attach") {
		t.Fatal("attach override", err)
	}
	if err := Run([]string{"mcp", "--attach", "--read-only"}, Assets{}); err == nil {
		t.Fatal("ambiguous attach")
	}
	path := filepath.Join(t.TempDir(), "artifacts")
	tr := &Terminal{assets: testAssets(t), core: engine.New(), settings: workspace.Default()}
	defer tr.core.Close()
	o, err := tr.options(path, true)
	if err != nil || !o.ReadOnly || o.View != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read-only startup wrote files", err)
	}
	if _, err := tr.options(path, false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		t.Fatal(err)
	}
}

func TestMCPSettingsConflictAndCapture(t *testing.T) {
	dir := t.TempDir()
	tr := &Terminal{assets: testAssets(t), core: engine.New(), settings: workspace.Default(), path: filepath.Join(dir, "workspace.json")}
	defer tr.core.Close()
	o, err := tr.options(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	startup := tr.Startup()
	_, err = o.Edit(func(p *workspace.Settings) error {
		p.Rules = []stream.Rule{{Name: "DMA", Pattern: "DMA stalled"}}
		p.Highlights = []string{"DMA"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.SaveSettings(startup.Settings, startup.Revision); err == nil {
		t.Fatal("stale desktop write succeeded")
	}
	_, err = o.Edit(func(p *workspace.Settings) error { p.FontSize = 40; return nil })
	if err == nil || tr.Startup().Revision != startup.Revision+1 {
		t.Fatal("invalid settings changed revision")
	}
	saved, err := workspace.Load(tr.path)
	if err != nil || len(saved.Rules) != 1 || saved.Rules[0].Name != "DMA" || saved.FontSize != 14 {
		t.Fatal(saved, err)
	}
	if err := tr.OpenExample(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for tr.core.Poll(0).Status.State == "IMPORTING" && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	c, err := tr.core.Capture(1)
	if err != nil || c.Rule != "DMA" || c.TriggerID != 119 || !c.Complete {
		t.Fatalf("custom rule #%d %q: %v", c.TriggerID, c.Rule, err)
	}
}

func TestViewCancellationReleasesSlot(t *testing.T) {
	tr := &Terminal{desktop: &desktop{}}
	d := tr.desktop
	s := &viewSession{desktop: d, control: true}
	d.session = s
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	wait := func() *viewCommand {
		t.Helper()
		for ctx.Err() == nil {
			if cmd := d.poll().Command; cmd != nil {
				return cmd
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("view command missing")
		return nil
	}
	done := make(chan error, 1)
	first, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _, err := s.view(first, harness.ViewRequest{}); done <- err }()
	old := wait()
	if _, err := s.view(ctx, harness.ViewRequest{}); err == nil || err.Error() != "VIEW_BUSY" {
		t.Fatal(err)
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	go func() { _, err := s.view(ctx, harness.ViewRequest{Format: "hex"}); done <- err }()
	fresh := wait()
	tr.ViewApplied(old.ID, harness.ViewState{}, "stale reply")
	if fresh.ID == old.ID || fresh.Request.Format != "hex" {
		t.Fatal(fresh)
	}
	if tr.PermitView(old.ID) || !tr.PermitView(fresh.ID) || tr.PermitView(fresh.ID) {
		t.Fatal("wrong, missing or duplicate view permit")
	}
	tr.ViewApplied(fresh.ID, harness.ViewState{Format: "hex"}, "")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestViewPermit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &desktop{}
		tr := &Terminal{desktop: d}
		s := &viewSession{desktop: d, control: true}
		d.session = s
		write := harness.ViewRequest{Format: "hex"}
		done := make(chan error, 1)
		start := func(ctx context.Context, in harness.ViewRequest) uint64 {
			t.Helper()
			go func() { _, err := s.view(ctx, in); done <- err }()
			synctest.Wait()
			cmd := d.poll().Command
			if cmd == nil {
				t.Fatal("view command missing")
			}
			return cmd.ID
		}
		ctx, cancel := context.WithCancel(t.Context())
		id := start(ctx, write)
		cancel()
		if tr.PermitView(id) || !errors.Is(<-done, context.Canceled) {
			t.Fatal("canceled command permitted")
		}
		if _, err := s.view(ctx, write); !errors.Is(err, context.Canceled) || d.poll().Command != nil {
			t.Fatal("pre-canceled command published", err)
		}
		short, stop := context.WithTimeout(t.Context(), 25*time.Millisecond)
		id = start(short, write)
		time.Sleep(25 * time.Millisecond)
		if tr.PermitView(id) || !errors.Is(<-done, context.DeadlineExceeded) {
			t.Fatal("shorter caller deadline ignored")
		}
		stop()
		id = start(t.Context(), write)
		time.Sleep(4 * time.Second)
		if tr.PermitView(id) || !errors.Is(<-done, context.DeadlineExceeded) {
			t.Fatal("expired command permitted")
		}
		id = start(t.Context(), write)
		tr.ViewApplied(id, harness.ViewState{}, "")
		if err := <-done; err == nil {
			t.Fatal("unpermitted success")
		}
		id = start(t.Context(), write)
		tr.ViewApplied(id, harness.ViewState{}, "search failed")
		if err := <-done; err == nil || err.Error() != "search failed" {
			t.Fatal(err)
		}
		id = start(t.Context(), write)
		time.Sleep(4*time.Second - time.Millisecond)
		if !tr.PermitView(id) || tr.PermitView(id) {
			t.Fatal("permit must be issued exactly once")
		}
		time.Sleep(time.Millisecond)
		tr.ViewApplied(id, harness.ViewState{}, "")
		if err := <-done; !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "unknown") {
			t.Fatal(err)
		}
		ctx, cancel = context.WithCancel(t.Context())
		id = start(ctx, write)
		if !tr.PermitView(id) {
			t.Fatal("permit missing")
		}
		cancel()
		tr.ViewApplied(id, harness.ViewState{}, "")
		if err := <-done; !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "unknown") {
			t.Fatal("canceled after permit", err)
		}
		ctx, cancel = context.WithCancel(t.Context())
		id = start(ctx, write)
		if !tr.PermitView(id) {
			t.Fatal("permit missing")
		}
		tr.ViewApplied(id, harness.ViewState{}, "")
		cancel()
		if err := <-done; err != nil {
			t.Fatal("accepted reply lost to subsequent cancellation", err)
		}
		id = start(t.Context(), write)
		if _, err := tr.SetMCPMode(harness.Off); err != nil {
			t.Fatal(err)
		}
		if tr.PermitView(id) || !errors.Is(<-done, context.Canceled) {
			t.Fatal("revoked session permitted")
		}
		old := s
		s = &viewSession{desktop: d, control: true}
		d.session = s
		id = start(t.Context(), write)
		if !tr.PermitView(id) {
			t.Fatal("new session permit missing")
		}
		if _, err := tr.SetMCPMode(harness.Off); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "unknown") {
			t.Fatal("sharing stopped after permit", err)
		}
		s = &viewSession{desktop: d}
		d.session = s
		if _, err := old.view(t.Context(), write); err == nil {
			t.Fatal("old session reused")
		}
		if _, err := s.view(t.Context(), write); err == nil {
			t.Fatal("read-only session accepted a mutation")
		}
		id = start(t.Context(), harness.ViewRequest{})
		if tr.PermitView(id) {
			t.Fatal("read granted a write permit")
		}
		tr.ViewApplied(id, harness.ViewState{}, "")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestViewListenerStartup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &desktop{}
		tr := &Terminal{desktop: d}
		failed := errors.New("listen failed")
		done := make(chan error, 1)
		var old harness.Options
		var id uint64
		_, err := d.listen("", harness.Options{}, func(_ string, o harness.Options) (*harness.Local, error) {
			old = o
			go func() {
				_, err := o.View(t.Context(), harness.ViewRequest{Format: "ascii"})
				done <- err
			}()
			synctest.Wait()
			cmd := d.poll().Command
			if cmd == nil {
				t.Fatal("first client rejected before listen returned")
			}
			id = cmd.ID
			return nil, failed
		})
		if !errors.Is(err, failed) || !errors.Is(<-done, context.Canceled) {
			t.Fatal("listener failure did not revoke the pending request", err)
		}
		if tr.PermitView(id) || d.poll().Command != nil || d.session != nil || d.local != nil {
			t.Fatal("failed listener retained authority")
		}
		if _, err := old.View(t.Context(), harness.ViewRequest{}); err == nil {
			t.Fatal("callback from a failed listener accepted")
		}
	})
}
