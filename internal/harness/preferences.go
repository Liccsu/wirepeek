package harness

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/workspace"
)

type settingsPatch struct {
	Rules           *[]stream.Rule `json:"rules,omitempty" jsonschema:"Replace trigger rules (name, pattern). Up to 32 Go regexes. Empty disables new captures."`
	RestoreRules    bool           `json:"restoreRules,omitempty" jsonschema:"Restore the five built-in fault triggers"`
	Highlights      *[]string      `json:"highlights,omitempty" jsonschema:"Up to 16 keywords or /Go regex/ patterns. Empty clears."`
	Theme           string         `json:"theme,omitempty" jsonschema:"system, dark or light"`
	FontSize        *int           `json:"fontSize,omitempty" jsonschema:"12..20 pixels"`
	Timestamps      *bool          `json:"timestamps,omitempty"`
	Wrap            *bool          `json:"wrap,omitempty"`
	ConnectionWidth *int           `json:"connectionWidth,omitempty" jsonschema:"256..420 or 0 to reset"`
	InspectorWidth  *int           `json:"inspectorWidth,omitempty" jsonschema:"300..580 or 0 to reset"`
}

func (in settingsPatch) apply(p *workspace.Settings) error {
	if in.Rules != nil && in.RestoreRules {
		return fmt.Errorf("choose rules or restoreRules")
	}
	if in.RestoreRules {
		p.Rules = stream.DefaultRules
	}
	if in.Rules != nil {
		p.Rules = *in.Rules
	}
	if in.Highlights != nil {
		p.Highlights = *in.Highlights
	}
	if in.Theme != "" {
		p.Theme = in.Theme
	}
	if in.FontSize != nil {
		p.FontSize = *in.FontSize
	}
	if in.Timestamps != nil {
		p.Timestamps = *in.Timestamps
	}
	if in.Wrap != nil {
		p.Wrap = *in.Wrap
	}
	if in.ConnectionWidth != nil {
		p.ConnectionWidth = *in.ConnectionWidth
	}
	if in.InspectorWidth != nil {
		p.InspectorWidth = *in.InspectorWidth
	}
	return nil
}

type saveProfileInput struct {
	Name    string      `json:"name"`
	Config  LinkOptions `json:"config"`
	Mode    string      `json:"mode" jsonschema:"ascii (UTF-8), gbk, gb18030 or hex"`
	Ending  string      `json:"ending" jsonschema:"lf, crlf or raw"`
	Replace bool        `json:"replace,omitempty"`
}

// ViewRequest contains only declared presentation operations. There is no
// script evaluation or generic invocation of methods on the desktop bridge.
// A read must arrive as {}. JSON v2 needs omitzero for numeric IDs, while
// the MCP schema uses omitempty for optional inputs.
type ViewRequest struct {
	Format      string         `json:"format,omitempty" jsonschema:"ascii or hex"`
	Follow      *bool          `json:"follow,omitempty" jsonschema:"True resumes live display, false freezes it"`
	Connections *bool          `json:"connections,omitempty"`
	Inspector   *bool          `json:"inspector,omitempty"`
	CaptureID   uint64         `json:"captureId,omitempty,omitzero" jsonschema:"Open this capture in the terminal"`
	LineID      uint64         `json:"lineId,omitempty,omitzero" jsonschema:"Pause and center the terminal on this retained line ID"`
	Search      *SearchPattern `json:"search,omitempty" jsonschema:"Show matching logs using a single line of text without CR or LF. Sets the view format and pauses live display. Use follow=true to clear."`
	SendMode    string         `json:"sendMode,omitempty" jsonschema:"Desktop send bar only. ascii (UTF-8), gbk, gb18030 or hex. Does not transmit."`
	Ending      string         `json:"ending,omitempty" jsonschema:"Desktop send bar only. raw, lf or crlf."`
}
type ViewState struct {
	Exclude     bool   `json:"exclude"`
	Format      string `json:"format"`
	Follow      bool   `json:"follow"`
	Connections bool   `json:"connections"`
	Inspector   bool   `json:"inspector"`
	CaptureID   uint64 `json:"captureId"`
	Filter      string `json:"filter"`
	Regex       bool   `json:"regex"`
	Case        bool   `json:"case"`
	Matches     int    `json:"matches"`
	LineID      uint64 `json:"lineId"`
	SendMode    string `json:"sendMode"`
	Ending      string `json:"ending"`
}

func (in *ViewRequest) validate() error {
	if in.Format != "" && in.Format != "ascii" && in.Format != "hex" {
		return fmt.Errorf("format must be ascii or hex")
	}
	if in.SendMode != "" && !stream.ValidSendMode(in.SendMode) {
		return fmt.Errorf("sendMode must be ascii, gbk, gb18030 or hex")
	}
	if in.Ending != "" && in.Ending != "raw" && in.Ending != "lf" && in.Ending != "crlf" {
		return fmt.Errorf("ending must be raw, lf or crlf")
	}
	if in.CaptureID != 0 && in.LineID != 0 || (in.CaptureID != 0 || in.LineID != 0) && in.Search != nil {
		return fmt.Errorf("choose one of captureId, lineId or search")
	}
	if in.Follow != nil && *in.Follow && (in.CaptureID != 0 || in.LineID != 0 || in.Search != nil) {
		return fmt.Errorf("viewing a capture, line or search pauses the view")
	}
	if in.Search != nil {
		// HTML search inputs strip CR and LF on assignment.
		if strings.ContainsAny(in.Search.Text, "\r\n") {
			return fmt.Errorf("set_view search must be a single line without CR or LF")
		}
		if err := engine.ValidateSearch(in.Search.query()); err != nil {
			return err
		}
		format := "ascii"
		if in.Search.Hex {
			format = "hex"
		}
		if in.Format != "" && in.Format != format {
			return fmt.Errorf("format conflicts with search.hex")
		}
		in.Format = format
	}
	return nil
}

func publicSettings(cfg workspace.Settings) workspace.Settings {
	cfg.Profiles = slices.Clone(cfg.Profiles)
	for i, p := range cfg.Profiles {
		cfg.Profiles[i].Config = publicConfig(p.Config)
		cfg.Profiles[i].Commands = nil
		cfg.Profiles[i].Plot = nil
	}
	return cfg
}

func (s *service) preferences() {
	tool(s, "get_settings", "Read connection profiles, trigger rules, highlights and display preferences. Does not return credentials or command history.", read, func(_ context.Context, _ empty) (any, error) {
		return publicSettings(s.Settings()), nil
	})
	tool(s, "update_settings", "Change only supplied preferences. Changing trigger rules truncates active captures. Persists in desktop or an explicit workspace.", control, func(_ context.Context, in settingsPatch) (any, error) {
		cfg, err := s.Edit(in.apply)
		return publicSettings(cfg), err
	})
	tool(s, "save_profile", "Save a named connection and send format. No automatic connection. Explicit replace required to overwrite.", control, func(_ context.Context, in saveProfileInput) (any, error) {
		c, err := in.Config.config()
		if err != nil {
			return nil, err
		}
		p := workspace.Profile{Name: strings.TrimSpace(in.Name), Config: c, Mode: in.Mode, Ending: in.Ending}
		_, err = s.Edit(func(cfg *workspace.Settings) error {
			i := slices.IndexFunc(cfg.Profiles, func(old workspace.Profile) bool { return old.Name == p.Name })
			if i >= 0 && !in.Replace {
				return fmt.Errorf("PROFILE_EXISTS: %q", p.Name)
			}
			if i >= 0 && len(cfg.Profiles[i].Commands) > 0 {
				return fmt.Errorf("PROFILE_COMMANDS: 请在桌面端更新含收藏命令的方案")
			}
			if i >= 0 && cfg.Profiles[i].Plot != nil {
				return fmt.Errorf("PROFILE_PLOT: 请在桌面端更新含绘图设置的方案")
			}
			// Inline MCP fields cannot express a desktop USB binding.
			if i >= 0 && cfg.Profiles[i].Config.SerialBinding != "" {
				return fmt.Errorf("SERIAL_IDENTITY: 请在桌面端更新已绑定的串口方案")
			}
			profiles := []workspace.Profile{p}
			for _, old := range cfg.Profiles {
				if old.Name != p.Name {
					profiles = append(profiles, old)
				}
			}
			cfg.Profiles = profiles
			return nil
		})
		return p, err
	})
	tool(s, "delete_profile", "Remove one saved profile by exact name. The active link stays open.", control, func(_ context.Context, in struct {
		Name string `json:"name"`
	}) (any, error) {
		_, err := s.Edit(func(cfg *workspace.Settings) error {
			i := slices.IndexFunc(cfg.Profiles, func(p workspace.Profile) bool { return p.Name == in.Name })
			if i < 0 {
				return fmt.Errorf("PROFILE_NOT_FOUND: %q", in.Name)
			}
			if len(cfg.Profiles[i].Commands) > 0 {
				return fmt.Errorf("PROFILE_COMMANDS: 请在桌面端删除含收藏命令的方案")
			}
			if cfg.Profiles[i].Plot != nil {
				return fmt.Errorf("PROFILE_PLOT: 请在桌面端删除含绘图设置的方案")
			}
			cfg.Profiles = slices.Delete(slices.Clone(cfg.Profiles), i, i+1)
			return nil
		})
		return fields{"deleted": in.Name}, err
	})
	if s.View != nil {
		tool(s, "get_view", "Read the attached window's terminal format, follow state, panels, filter and open capture.", read, func(ctx context.Context, _ empty) (any, error) {
			return s.View(ctx, ViewRequest{})
		})
		tool(s, "set_view", "Update the attached window and return the applied view. A narrow window can display only one side panel.", control, func(ctx context.Context, in ViewRequest) (any, error) {
			if err := in.validate(); err != nil {
				return nil, err
			}
			if in.CaptureID != 0 {
				if _, err := s.Engine.Capture(in.CaptureID); err != nil {
					return nil, err
				}
			}
			return s.View(ctx, in)
		})
	}
}
