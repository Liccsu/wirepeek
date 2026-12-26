package app

import (
	"fmt"
	"os"
	"runtime"
	"slices"

	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/transport"
	"github.com/Liccsu/wirepeek/internal/workspace"
	"github.com/egoist/mygo"
)

type Startup struct {
	JLinkRuntime transport.JLinkRuntimeInfo `json:"jlinkRuntime"`
	Version      string                     `json:"version"`
	Arch         string                     `json:"arch"`
	Revision     uint64                     `json:"revision"`
	Settings     workspace.Settings         `json:"settings"`
	Defaults     []stream.Rule              `json:"defaults"`
	Bundled      bool                       `json:"bundled"`
	RTTDevices   []transport.RTTDevice      `json:"rttDevices"`
	OS           string                     `json:"os"`
	Warning      string                     `json:"warning"`
}

func (t *Terminal) Startup() Startup {
	t.prefsMu.Lock()
	defer t.prefsMu.Unlock()
	version, _ := t.version()
	data := Startup{
		JLinkRuntime: transport.JLinkInfo(),
		Version:      version, Arch: runtime.GOARCH,
		Defaults: stream.DefaultRules, OS: runtime.GOOS,
		RTTDevices: transport.RTTDevices(),
		Bundled:    runtime.GOOS == "windows" && runtime.GOARCH == "amd64" && os.Getenv("WIREPEEK_OPENOCD") == "",
	}
	if t.loadErr != nil {
		data.Warning = t.loadErr.Error()
	}
	data.Settings = t.settings
	data.Revision = t.revision.Load()
	return data
}

func (t *Terminal) apply(s workspace.Settings) error {
	if !slices.Equal(t.settings.Rules, s.Rules) {
		if err := t.core.Rules(s.Rules); err != nil {
			return err
		}
	}
	if !slices.Equal(t.settings.Highlights, s.Highlights) {
		if err := t.core.Highlights(s.Patterns()); err != nil {
			return err
		}
	}
	t.settings = s
	return nil
}

func (t *Terminal) SaveSettings(s workspace.Settings, revision uint64) (uint64, error) {
	err := t.edit(func(next *workspace.Settings) error {
		if revision != t.revision.Load() {
			return fmt.Errorf("设置已被其他客户端更新，请重试。")
		}
		if err := checkProfileBindings(next.Profiles, s.Profiles, transport.PortDetails); err != nil {
			return err
		}
		*next = s
		return nil
	})
	return revision + 1, err
}

// Recheck changed profiles against the displayed key, without requiring
// disconnected adapters to be present for unrelated settings edits.
func checkProfileBindings(old, next []workspace.Profile, scan func() ([]transport.PortInfo, error)) error {
	var ports []transport.PortInfo
	for _, profile := range next {
		c := profile.Config
		unchanged := false
		for _, prior := range old {
			if prior.Name != profile.Name {
				continue
			}
			prev := prior.Config
			unchanged = prev == c
			if len(prior.Commands) > 0 && (prev.Kind != c.Kind || prev.Address != c.Address || prev.RTT != c.RTT ||
				prev.SerialBinding != c.SerialBinding || prev.SerialBinding == "" && prev.Port != c.Port) {
				return fmt.Errorf("此方案含收藏命令，请为不同设备另存方案")
			}
			if prev.SerialBinding != "" && prev.SerialBinding != c.SerialBinding {
				return transport.ErrSerialIdentity
			}
		}
		if !unchanged && c.Kind == "rtt" && c.RTT.Backend == "segger" {
			return fmt.Errorf("旧版 RTT 方案已停用，请改用 USB 直连")
		}
		if c.SerialBinding == "" || unchanged {
			continue
		}
		if ports == nil {
			var err error
			ports, err = scan()
			if err != nil {
				return transport.ErrSerialIdentity
			}
		}
		if err := transport.CheckSerialBinding(c.Port, string(c.SerialBinding), ports); err != nil {
			return err
		}
	}
	return nil
}

func (t *Terminal) edit(change func(*workspace.Settings) error) error {
	t.prefsMu.Lock()
	defer t.prefsMu.Unlock()
	if t.loadErr != nil {
		return t.loadErr
	}
	s := t.settings
	if err := change(&s); err != nil {
		return err
	}
	if t.path != "" {
		if err := workspace.Save(t.path, s); err != nil {
			return err
		}
	} else if err := s.Validate(); err != nil {
		return err
	}
	changedTheme := t.settings.Theme != s.Theme
	if err := t.apply(s); err != nil {
		return err
	}
	t.revision.Add(1)
	if changedTheme && t.desktop != nil {
		mygo.Theme.SetSource(mygo.ThemeSource(s.Theme))
	}
	return nil
}
