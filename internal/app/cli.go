package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/harness"
	"github.com/Liccsu/wirepeek/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type desktopConfig struct {
	mode, root string
}

func desktopFlags(args []string) (desktopConfig, error) {
	cfg := desktopConfig{mode: harness.Off}
	// Leave platform-specific launch arguments to the native shell.
	if len(args) == 0 || !strings.HasPrefix(args[0], "--mcp") {
		return cfg, nil
	}
	fs := flag.NewFlagSet("wirepeek", flag.ContinueOnError)
	fs.StringVar(&cfg.mode, "mcp", harness.Off, "desktop MCP access: off, read-only or control")
	fs.StringVar(&cfg.root, "mcp-root", "", "directory for MCP recordings, imports and exports")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if fs.NArg() != 0 {
		return cfg, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if cfg.mode != harness.Off && cfg.mode != harness.ReadOnly && cfg.mode != harness.Control {
		return cfg, fmt.Errorf("--mcp must be off, read-only or control")
	}
	return cfg, nil
}

func artifactRoot(path string) (string, error) {
	if path == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(base, "wirepeek", "artifacts")
	}
	return filepath.Abs(path)
}

func (t *Terminal) version() (string, error) {
	var app struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(t.assets.Manifest, &app); err != nil {
		return "", fmt.Errorf("mygo.json: %w", err)
	}
	return app.Version, nil
}

func (t *Terminal) options(root string, readOnly bool) (harness.Options, error) {
	version, err := t.version()
	if err != nil {
		return harness.Options{}, err
	}
	path, err := artifactRoot(root)
	if err != nil {
		return harness.Options{}, err
	}
	if !readOnly {
		if err := os.MkdirAll(path, 0700); err != nil {
			return harness.Options{}, err
		}
	}
	opts := harness.Options{
		Engine: t.core, Root: path, Example: t.assets.Example, ReadOnly: readOnly, Version: version,
		Settings: func() workspace.Settings { return t.Startup().Settings },
		Edit: func(change func(*workspace.Settings) error) (workspace.Settings, error) {
			err := t.edit(change)
			return t.Startup().Settings, err
		},
	}
	if t.desktop != nil {
		opts.Changed = t.desktop.changed
	}
	return opts, nil
}

// No desktop window, native dialogs or implicit access to the user's
// desktop settings. The attached proxy does not create an engine at all.
func runMCP(args []string, assets Assets) (err error) {
	fs := flag.NewFlagSet("wirepeek mcp", flag.ContinueOnError)
	attach := fs.Bool("attach", false, "use the already-authorized wirepeek desktop")
	readOnly := fs.Bool("read-only", false, "publish only observation tools")
	root := fs.String("root", "", "directory for recording, import and export")
	path := fs.String("workspace", "", "trusted workspace JSON for settings and profiles (default: in memory)")
	example := fs.Bool("example", false, "load the included UART trace at startup")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *attach {
		if fs.NFlag() != 1 {
			return fmt.Errorf("--attach uses the desktop's permissions, workspace and root; do not combine with standalone flags")
		}
		dir, err := harness.Location()
		if err != nil {
			return err
		}
		return harness.Attach(ctx, dir)
	}
	t := &Terminal{assets: assets, core: engine.New(), settings: workspace.Default(), path: *path}
	defer func() {
		t.core.Close()
		if r := t.core.Poll(0).Recording; r.Error != "" || r.Dropped != 0 {
			err = errors.Join(err, fmt.Errorf("recording: %s dropped=%d", r.Error, r.Dropped))
		}
	}()
	if t.path != "" {
		s, err := workspace.Load(t.path)
		if err != nil {
			return err
		}
		if err := t.apply(s); err != nil {
			return err
		}
	}
	opts, err := t.options(*root, *readOnly)
	if err != nil {
		return err
	}
	if *example {
		if err := t.OpenExample(); err != nil {
			return err
		}
		for {
			st := t.core.Update(0, 0, 0, true).Status
			if st.State != "IMPORTING" {
				if st.Error != "" {
					return errors.New(st.Error)
				}
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	err = harness.New(opts).Run(ctx, &mcp.StdioTransport{MaxLineLength: harness.MaxMessage})
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return nil
	}
	return err
}
