package transport

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func commanderConfig() Config {
	return Config{Kind: "rtt", ReconnectMS: 1500, RTT: RTTConfig{
		Backend: RTTBackendSEGGER, Probe: "jlink", Device: "STM32H743ZI", Transport: "swd", SpeedKHz: 4000,
	}}
}

func TestCommanderConfig(t *testing.T) {
	if commanderReady.MatchString("Connecting to J-Link via USB...O.K.\r\nJ-Link>") ||
		!commanderReady.MatchString("Connecting to target via SWD\r\nO.K.\r\nJ-Link>") ||
		!commanderFailed.MatchString("Device not found") {
		t.Fatal("incorrect Commander startup detection")
	}
	cfg := commanderConfig()
	meta := cfg.Metadata()
	if err := cfg.Validate(); err != nil || meta["device"] != "STM32H743ZI" || meta["search_address"] != "" || meta["search_size"] != "" {
		t.Fatal(err, meta)
	}
	for _, bad := range []func(*Config){
		func(c *Config) { c.RTT.Device = "" },
		func(c *Config) { c.RTT.Device = "-AutoConnect" },
		func(c *Config) { c.RTT.Device = "STM32\nH7" },
		func(c *Config) { c.RTT.Device = "x -If JTAG" },
		func(c *Config) { c.RTT.Probe = "stlink" },
		func(c *Config) { c.Address = "192.0.2.2:123" },
		func(c *Config) { c.RTT.ProbeSerial = "-1" },
		func(c *Config) { c.RTT.Executable = "another" },
		func(c *Config) { c.RTT.ExactAddress = true },
		func(c *Config) { c.RTT.SearchSize = 123 },
		func(c *Config) { c.RTT.SearchAddress = "0xFFFFFFFF"; c.RTT.SearchSize = 32768 },
	} {
		c := cfg
		bad(&c)
		if c.Validate() == nil {
			t.Errorf("invalid config accepted: %+v", c)
		}
	}
	cfg.Address = "127.0.0.1:19888"
	cfg.RTT.Transport, cfg.RTT.ProbeSerial = "jtag", "123456"
	want := "-Device STM32H743ZI -If JTAG -Speed 4000 -RTTTelnetPort 19888 -ExitOnError 1 -AutoConnect 1 -JTAGConf -1,-1 -USB 123456"
	if err := cfg.Validate(); err != nil || strings.Join(commanderArgs(cfg), " ") != want {
		t.Fatal(err, commanderArgs(cfg))
	}
}

func TestFindCommanderInstallations(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Program Files (x86)", "SEGGER")
	for _, dir := range []string{"JLink_V646h", "JLink_V810", "JLink"} {
		path := filepath.Join(root, dir, "JLink.exe")
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("test"), 0755); err != nil {
			t.Fatal(err)
		}
		if got := installedCommander([]string{root}, []string{"JLink.exe"}); got != path {
			t.Fatalf("got %q want %q", got, path)
		}
	}
	t.Setenv("WIREPEEK_JLINK", "non-absolute")
	if _, err := findCommander(); err == nil {
		t.Error("relative override accepted")
	}
}

// Model an interactive Commander with a local RTT listener. A real process
// requires stdin to stay open, including when no commands are being typed.
func runFakeCommander(mode string) int {
	args := os.Args[1:]
	i := slices.Index(args, "-RTTTelnetPort")
	if i < 0 || i+1 >= len(args) || args[i+1] == "0" {
		return 2
	}
	cfg := commanderConfig()
	cfg.Address = "127.0.0.1:" + args[i+1]
	if !slices.Equal(args, commanderArgs(cfg)) {
		return 3
	}
	l, err := net.Listen("tcp4", cfg.Address)
	if err != nil {
		return 4
	}
	defer l.Close()
	go func() {
		var b [1]byte
		os.Stdin.Read(b[:])
		os.Exit(5)
	}()
	if mode == "failure" {
		fmt.Fprintln(os.Stderr, "Connecting to J-Link via USB...FAILED: Cannot connect to J-Link.")
		l.Accept()
		return 6
	}
	fmt.Println("Connecting to target via SWD")
	fmt.Println("Cortex-M7 identified.")
	fmt.Print("J-Link>")
	conn, err := l.Accept()
	if err != nil {
		return 7
	}
	defer conn.Close()
	if _, err := io.Copy(conn, conn); err != nil {
		return 8
	}
	return 0
}

func TestCommanderProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WIREPEEK_JLINK", exe)
	t.Setenv("WIREPEEK_OPENOCD", "must-not-be-called")
	for _, mode := range []string{"auto", "address", "range", "failure"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("WIREPEEK_COMMANDER_HELPER", mode)
			cfg := commanderConfig()
			var header string
			switch mode {
			case "address":
				cfg.RTT.SearchAddress, cfg.RTT.ExactAddress = "0x2000c000", true
				header = "$$SEGGER_TELNET_ConfigStr=SetRTTAddr;0x2000C000$$"
			case "range":
				cfg.RTT.Channel, cfg.RTT.SearchAddress, cfg.RTT.SearchSize = 2, "0x20000000", 98304
				header = "$$SEGGER_TELNET_ConfigStr=RTTCh;2;SetRTTSearchRanges;0x20000000 0x18000$$"
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			link, err := Open(ctx, cfg, func(Status) {})
			if mode == "failure" {
				if link != nil || err == nil || !strings.Contains(err.Error(), "Cannot connect to J-Link") {
					t.Fatalf("false connection or lost diagnostics: %v %v", link, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer link.Close()
			sock := link.(*rttLink).Link.(*tcpLink)
			if err := sock.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			const payload = "RTT\x00\xff\r\n"
			if _, err := io.WriteString(link, payload); err != nil {
				t.Fatal(err)
			}
			want := header + payload
			got := make([]byte, len(want))
			if _, err := io.ReadFull(link, got); err != nil || string(got) != want {
				t.Fatalf("got %q err %v", got, err)
			}
			if err := link.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNoLateCommanderConfig(t *testing.T) {
	c, peer := net.Pipe()
	defer c.Close()
	defer peer.Close()
	if err := configureCommander(c, RTTConfig{Channel: 1}, time.Now().Add(-time.Second)); err == nil {
		t.Fatal("late configuration accepted")
	}
}
