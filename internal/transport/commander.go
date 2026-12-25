package transport

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	jlinkDevice     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,95}$`)
	jlinkSerial     = regexp.MustCompile(`^[0-9]{1,10}$`)
	commanderReady  = regexp.MustCompile(`(?ims)\bidentified\.|connecting to target.*^\s*J-Link>\s*$`)
	commanderFailed = regexp.MustCompile(`(?i)cannot connect|could not connect|failed to connect|unable to connect|no (?:emulator|J-Link)(?: device)? found|unknown (?:device|command line)|device (?:.* )?not (?:found|supported)|connecting to J-Link via USB\.\.\.FAILED`)
)

// ValidJLinkDevice allows a part name, never a command-line option or script.
func ValidJLinkDevice(device string) bool { return jlinkDevice.MatchString(device) }

// Detect once for the initial UI choice. Re-resolve at connection time in case
// the software was installed or removed while WirePeek was running.
var HasCommander = sync.OnceValue(func() bool {
	_, err := findCommander()
	return err == nil
})

func findCommander() (string, error) {
	if path := os.Getenv("WIREPEEK_JLINK"); path != "" {
		if !filepath.IsAbs(path) {
			return "", fmt.Errorf("WIREPEEK_JLINK 必须是 J-Link Commander 的绝对路径")
		}
		exe, err := exec.LookPath(path)
		if err != nil {
			return "", fmt.Errorf("WIREPEEK_JLINK: %w", err)
		}
		return exe, nil
	}
	names := []string{"JLinkExe"}
	roots := []string{"/opt/SEGGER"}
	switch runtime.GOOS {
	case "windows":
		names = []string{"JLink.exe", "JLink_x64.exe"}
		roots = nil
		for _, key := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
			if dir := os.Getenv(key); filepath.IsAbs(dir) {
				roots = append(roots, filepath.Join(dir, "SEGGER"))
			}
		}
	case "darwin":
		roots = append(roots, "/Applications/SEGGER")
	}
	if path := installedCommander(roots, names); path != "" {
		return path, nil
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
			return path, nil
		}
	}
	return "", fmt.Errorf("未找到 J-Link Commander。请安装 SEGGER J-Link Software Pack，或将 WIREPEEK_JLINK 指向 Commander 程序")
}

func installedCommander(roots, names []string) string {
	for _, root := range roots {
		// Prefer the normal installation (also the current symlink on Linux),
		// then versioned directories such as JLink_V646h on older Windows PCs.
		dirs := []string{"JLink"}
		entries, _ := os.ReadDir(root)
		for i := len(entries) - 1; i >= 0; i-- {
			name := entries[i].Name()
			if strings.HasPrefix(name, "JLink_V") {
				dirs = append(dirs, name)
			}
		}
		for _, dir := range dirs {
			for _, name := range names {
				if path, err := exec.LookPath(filepath.Join(root, dir, name)); err == nil {
					return path
				}
			}
		}
	}
	return ""
}

// Only attach. Do not issue reset, halt, go, flash or user-supplied commands.
func commanderArgs(c Config) []string {
	_, port, _ := net.SplitHostPort(c.Address)
	r := c.RTT
	args := []string{"-Device", r.Device, "-If", strings.ToUpper(r.Transport),
		"-Speed", strconv.Itoa(r.SpeedKHz), "-RTTTelnetPort", port, "-ExitOnError", "1", "-AutoConnect", "1"}
	if r.Transport == "jtag" {
		args = append(args, "-JTAGConf", "-1,-1")
	}
	if r.ProbeSerial != "" {
		args = append(args, "-USB", r.ProbeSerial)
	}
	return args
}

// https://kb.segger.com/J-Link_RTT_TELNET_Channel
// Automatic detection on channel 0 needs no handshake. For other settings the
// server treats a late config as target data, so fail closed well before 100 ms.
func configureCommander(conn net.Conn, r RTTConfig, started time.Time) error {
	var options []string
	if r.Channel != 0 {
		options = append(options, "RTTCh;"+strconv.Itoa(r.Channel))
	}
	if r.SearchAddress != "" {
		addr, err := strconv.ParseUint(r.SearchAddress, 0, 32)
		if err != nil {
			return err
		}
		if r.ExactAddress {
			options = append(options, fmt.Sprintf("SetRTTAddr;0x%X", addr))
		} else {
			options = append(options, fmt.Sprintf("SetRTTSearchRanges;0x%X 0x%X", addr, r.SearchSize))
		}
	}
	if len(options) == 0 {
		return nil
	}
	config := "$$SEGGER_TELNET_ConfigStr=" + strings.Join(options, ";") + "$$"
	deadline := started.Add(70 * time.Millisecond)
	if !time.Now().Before(deadline) {
		return fmt.Errorf("J-Link RTT 配置超时，未发送配置，请重连")
	}
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	n, err := io.WriteString(conn, config)
	if err != nil {
		return fmt.Errorf("J-Link RTT 配置失败: %w", err)
	}
	if n != len(config) {
		return io.ErrShortWrite
	}
	return conn.SetWriteDeadline(time.Time{})
}
