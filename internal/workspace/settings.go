// Package workspace persists only explicitly supported display and connection
// fields. Only explicitly saved commands belong in a profile.
package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/transport"
)

const maxFileBytes = 256 << 10

type Command struct {
	Data   string              `json:"data"`
	Mode   string              `json:"mode"`
	Ending string              `json:"ending"`
	CRC    *stream.CRC16Modbus `json:"crc,omitempty"`
}

type Profile struct {
	Plot     *Plot            `json:"plot,omitempty"`
	Commands []Command        `json:"commands,omitempty"`
	Name     string           `json:"name"`
	Config   transport.Config `json:"config"`
	Mode     string           `json:"mode"`
	Ending   string           `json:"ending"`
}

type Settings struct {
	LastRTTDevice string        `json:"lastRTTDevice,omitempty"`
	UpdateMode    string        `json:"updateMode,omitempty"` // empty is offline, including older workspaces
	Theme         string        `json:"theme"`
	FontSize      int           `json:"fontSize"`
	Timestamps    bool          `json:"timestamps"`
	Wrap          bool          `json:"wrap"`
	Profiles      []Profile     `json:"profiles"`
	Rules         []stream.Rule `json:"rules"`
	Highlights    []string      `json:"highlights"`

	// Zero means fit the default to the current display. Older workspaces
	// have no panel widths and retain that behavior.
	ConnectionWidth int `json:"connectionWidth,omitempty"`
	InspectorWidth  int `json:"inspectorWidth,omitempty"`
}

func Default() Settings {
	return Settings{Theme: "system", FontSize: 14, Timestamps: true, Wrap: true,
		Profiles: []Profile{}, Rules: stream.DefaultRules, Highlights: []string{}}
}

func (s Settings) Patterns() []string {
	patterns := make([]string, len(s.Highlights))
	for i, h := range s.Highlights {
		if len(h) >= 2 && h[0] == '/' && h[len(h)-1] == '/' {
			patterns[i] = h[1 : len(h)-1]
		} else {
			patterns[i] = "(?i)" + regexp.QuoteMeta(h)
		}
	}
	return patterns
}

func (s Settings) Validate() error {
	if _, ok := transport.LookupRTTDevice(s.LastRTTDevice); s.LastRTTDevice != "" && !ok {
		return fmt.Errorf("无效的 RTT 芯片型号")
	}
	if s.UpdateMode != "" && s.UpdateMode != "check" && s.UpdateMode != "auto" {
		return fmt.Errorf("无效的更新方式")
	}
	if s.Theme != "system" && s.Theme != "dark" && s.Theme != "light" || s.FontSize < 12 || s.FontSize > 20 {
		return fmt.Errorf("无效的主题或字号")
	}
	if s.ConnectionWidth != 0 && (s.ConnectionWidth < 256 || s.ConnectionWidth > 420) {
		return fmt.Errorf("连接栏宽度须在 256–420 之间")
	}
	if s.InspectorWidth != 0 && (s.InspectorWidth < 300 || s.InspectorWidth > 580) {
		return fmt.Errorf("快照栏宽度须在 300–580 之间")
	}
	if s.Profiles == nil || s.Rules == nil || s.Highlights == nil {
		return fmt.Errorf("设置文件缺少连接方案、触发规则或高亮列表")
	}
	if len(s.Profiles) > 24 {
		return fmt.Errorf("最多保存 24 个连接")
	}
	commandBytes := 0
	seen := make(map[string]bool)
	for _, p := range s.Profiles {
		if strings.TrimSpace(p.Name) == "" || len(p.Name) > 128 || seen[p.Name] {
			return fmt.Errorf("连接名称为空、过长或重复")
		}
		seen[p.Name] = true
		if p.Plot != nil && !p.Plot.valid() {
			return fmt.Errorf("方案 %s 的绘图设置无效，请检查字段、单位、阈值、滤波和插值参数", p.Name)
		}
		if len(p.Commands) > 32 {
			return fmt.Errorf("每个方案最多收藏 32 条命令")
		}
		for i, c := range p.Commands {
			commandBytes += len(c.Data)
			if commandBytes > maxFileBytes {
				return fmt.Errorf("收藏命令超过工作区大小限制")
			}
			// The desktop editor uses LF internally. Never silently change a stored CR on restore.
			if strings.ContainsRune(c.Data, '\r') || c.Mode == "hex" && strings.ContainsRune(c.Data, '\n') {
				return fmt.Errorf("收藏文本内部请用 LF 换行，HEX 请用空格分隔")
			}
			if _, err := stream.EncodeWithCRC(c.Data, c.Mode, c.Ending, c.CRC); err != nil {
				return fmt.Errorf("方案 %s 的第 %d 条收藏命令格式无效", p.Name, i+1)
			}
			for _, prior := range p.Commands[:i] {
				if reflect.DeepEqual(prior, c) {
					return fmt.Errorf("命令已收藏")
				}
			}
		}
		if err := validateStoredConfig(p.Config); err != nil {
			return fmt.Errorf("%s: %w", p.Name, err)
		}
		if !stream.ValidSendMode(p.Mode) || (p.Ending != "raw" && p.Ending != "lf" && p.Ending != "crlf") {
			return fmt.Errorf("%s 发送格式无效", p.Name)
		}
	}
	if _, err := stream.NewDetector(s.Rules); err != nil {
		return err
	}
	if len(s.Highlights) > 16 {
		return fmt.Errorf("最多设置 16 条高亮规则")
	}
	for i, p := range s.Patterns() {
		if p == "" || len(p) > 512 {
			return fmt.Errorf("第 %d 条高亮规则需要 1–512 字节", i+1)
		}
		if _, err := regexp.Compile(p); err != nil {
			return fmt.Errorf("第 %d 条高亮规则: %w", i+1, err)
		}
	}
	return nil
}

// Retain old profiles (including commands and plots) without turning a saved
// endpoint into a different executable connection. Transport rejects these.
var legacyPart = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,95}$`)

func validateStoredConfig(c transport.Config) error {
	r := &c.RTT
	if c.Kind == "rtt" && r.Backend == "segger" {
		if r.Probe != "jlink" || r.Executable != "" || r.Interface != "" || r.Target != "" || !legacyPart.MatchString(r.Device) {
			return fmt.Errorf("旧版 RTT 方案无效")
		}
		// Validate shared fields on a copy. No old part name may select RAM.
		r.Backend, r.Device = transport.RTTBackendJLink, ""
		if !r.ExactAddress && r.SearchAddress == "" && r.SearchSize == 0 {
			r.ExactAddress, r.SearchAddress = true, "0"
		}
	}
	return c.Validate()
}

func Load(path string) (Settings, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Settings{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err = errors.Join(err, f.Close()); err != nil {
		return Settings{}, err
	}
	if len(data) > maxFileBytes {
		return Settings{}, fmt.Errorf("设置文件超过 256 KiB")
	}
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, err
	}
	// Legacy free-form history must not make unrelated settings unreadable.
	if _, ok := transport.LookupRTTDevice(s.LastRTTDevice); !ok && legacyPart.MatchString(s.LastRTTDevice) {
		s.LastRTTDevice = ""
	}
	if err := s.Validate(); err != nil {
		return Settings{}, err
	}
	return s, nil
}

func Save(path string, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxFileBytes {
		return fmt.Errorf("设置文件超过 256 KiB")
	}
	return WriteFile(path, data)
}

func WriteFile(path string, data []byte) error {
	return WriteFileWithRename(path, data, func(temp string) error { return os.Rename(temp, path) })
}

// WriteFileWithRename stages and syncs a private file before handing
// only the final replacement to the caller.
func WriteFileWithRename(path string, data []byte, rename func(string) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".wirepeek-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = rename(f.Name())
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}
