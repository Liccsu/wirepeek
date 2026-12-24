// Package app connects the WirePeek engine to the MyGo desktop and MCP command.
package app

import (
	"fmt"
	"io/fs"
	"log"
	"path/filepath"
	"runtime"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/harness"
	"github.com/Liccsu/wirepeek/internal/update"
	"github.com/Liccsu/wirepeek/internal/workspace"
	"github.com/egoist/mygo"
)

// Assets holds the resources embedded by the executable.
type Assets struct {
	Frontend fs.FS
	Example  []byte
	Manifest []byte
}

// Run starts the desktop application or the standalone MCP command.
func Run(args []string, assets Assets) error {
	if len(args) > 0 && args[0] == "mcp" {
		return runMCP(args[1:], assets)
	}
	flags, err := desktopFlags(args)
	if err != nil {
		return err
	}
	web, err := fs.Sub(assets.Frontend, "frontend")
	if err != nil {
		return err
	}
	icon, err := fs.ReadFile(web, "icon.png")
	if err != nil {
		return err
	}
	core := engine.New()
	defer core.Close()
	mygo.App.SetName("wirepeek")
	mygo.SetFrontend(web)
	t := &Terminal{assets: assets, core: core, settings: workspace.Default(), desktop: &desktop{root: flags.root}}
	t.updates.client = update.New()
	defer t.channels.Close()
	defer func() {
		if _, err := t.SetMCPMode(harness.Off); err != nil {
			log.Printf("MCP: %v", err)
		}
	}()
	mygo.Bind(t)
	mygo.App.OnQuit(func() { t.channels.Close(); core.Close() })
	mygo.App.WhenReady(func() {
		dir, err := mygo.App.Path(mygo.PathUserData)
		if err == nil {
			t.path = filepath.Join(dir, "workspace.json")
			var s workspace.Settings
			if s, err = workspace.Load(t.path); err == nil {
				err = t.apply(s)
			}
		}
		if err != nil {
			t.loadErr = fmt.Errorf("无法加载设置，请检查 %s 后重启。%w", t.path, err)
		}
		mygo.Theme.SetSource(mygo.ThemeSource(t.settings.Theme))
		if flags.mode != harness.Off {
			if _, err := t.SetMCPMode(flags.mode); err != nil {
				t.desktop.report(err)
				log.Printf("MCP: %v", err)
			}
		}
		area := mygo.Screen.PrimaryDisplay().WorkArea
		width, height := 1440, 900
		if area.Width > 0 && area.Height > 0 {
			width, height = min(width, area.Width), min(height, area.Height)
		}
		win := mygo.NewWindow(mygo.WindowOptions{
			Title: "wirepeek", URL: "/", Width: width, Height: height,
			MinWidth: min(width, 900), MinHeight: min(height, 600),
			BackgroundColor: "light-dark(#fdfdfe, #191a1d)",
			StateKey:        "workbench",
			TitleBarStyle:   mygo.TitleBarHidden, TitleBarHeight: 52,
		})
		if runtime.GOOS == "darwin" {
			err = mygo.App.Dock.SetIcon(icon)
		} else {
			err = win.SetIcon(icon)
		}
		if err != nil {
			log.Printf("加载窗口图标失败 %v", err)
		}
		win.OnFileDrop(t.onFileDrop)
	})
	return mygo.App.Run()
}
