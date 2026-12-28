package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// Native uses the installed J-Link communication DLL. No RTT server or TCP port.
	RTTBackendNative = "native"
	// RTTBackendJLink runs the bundled OpenOCD with a generated config, so the
	// user never installs OpenOCD or writes interface/target .cfg files.
	RTTBackendJLink = "jlink"
	// RTTBackendOpenOCD runs a caller-supplied OpenOCD with explicit config files.
	RTTBackendOpenOCD = "openocd"
	// RTTBackendSocket attaches to an existing raw RTT TCP server.
	RTTBackendSocket = "socket"
)

type RTTConfig struct {
	Backend string `json:"backend"`

	// Bundled backend: these replace interface/target .cfg files.
	Probe     string `json:"probe"`
	Transport string `json:"transport"`
	SpeedKHz  int    `json:"speedKhz"`

	// Caller-supplied backend: explicit executable and config files.
	Executable string `json:"executable"`
	Interface  string `json:"interface"`
	Target     string `json:"target"`

	// Set for a single local open. Never read from a profile or an RPC.
	AllowConnectRetries bool   `json:"-"`
	JLinkRetryLibrary   string `json:"-"`

	// Shared by both process backends.
	ProbeSerial   string `json:"probeSerial"`
	Device        string `json:"device,omitempty"` // Search this device's SRAM.
	ExactAddress  bool   `json:"exactAddress,omitempty"`
	SearchAddress string `json:"searchAddress"`
	SearchSize    int    `json:"searchSize"`
	Channel       int    `json:"channel"`
}

// RTTDevice describes a single contiguous SRAM bank. Never guess RAM for unknown devices.
type RTTDevice struct {
	Name string `json:"name"`
	KiB  int    `json:"kib"`
}

func RTTDevices() []RTTDevice {
	return []RTTDevice{
		{"GD32F307ZG", 96},
		{"STM32F103C8", 20}, {"STM32F103CB", 20},
		{"STM32F103VE", 64}, {"STM32F103ZE", 64},
	}
}

const rttID = "SEGGER RTT"

func LookupRTTDevice(name string) (RTTDevice, bool) {
	for _, d := range RTTDevices() {
		if d.Name == name {
			return d, true
		}
	}
	return RTTDevice{}, false
}

// An old profile has neither device nor exactAddress and keeps its explicit range.
func (r RTTConfig) searchRange() (string, int, error) {
	if r.Backend == RTTBackendNative {
		// The loaded device database owns automatic detection. An optional
		// manual range does not replace the device used for target attach.
		if _, known := LookupRTTDevice(r.Device); !known {
			return "", 0, fmt.Errorf("请选择受支持的 J-Link 目标型号")
		}
		if !r.ExactAddress && r.SearchAddress == "" && r.SearchSize == 0 {
			return "", 0, nil
		}
		r.Device = ""
	}
	if r.Device != "" {
		if r.ExactAddress || r.SearchAddress != "" || r.SearchSize != 0 {
			return "", 0, fmt.Errorf("RTT device detection cannot be combined with a manual address or size")
		}
		if d, ok := LookupRTTDevice(r.Device); ok {
			return "0x20000000", d.KiB << 10, nil
		}
		return "", 0, fmt.Errorf("unknown RTT device %q, specify the RAM range instead", r.Device)
	}
	addr, err := strconv.ParseUint(r.SearchAddress, 0, 32)
	if err != nil {
		return "", 0, fmt.Errorf("RTT search address: %w", err)
	}
	size := r.SearchSize
	if r.ExactAddress {
		if size != 0 {
			return "", 0, fmt.Errorf("exact RTT address does not take a search size")
		}
		// Search exactly one signature, so an adjacent block cannot match.
		size = len(rttID)
	} else if size < 16 || size > 64<<20 {
		return "", 0, fmt.Errorf("RTT search size must be 16..67108864 bytes")
	}
	if addr+uint64(size) > 1<<32 {
		return "", 0, fmt.Errorf("RTT search range exceeds 32-bit address space")
	}
	return r.SearchAddress, size, nil
}

// probeDrivers maps the UI probe name to an OpenOCD adapter driver.
var probeDrivers = map[string]string{"jlink": "jlink", "stlink": "st-link", "cmsis-dap": "cmsis-dap"}
var probeSerialPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
var resetDiagnostic = regexp.MustCompile(`(?i)\b(target (has |was )?reset|reset (detected|event|asserted))\b`)

func (r RTTConfig) validate(host string) error {
	if r.Channel < 0 || r.Channel > 255 {
		return fmt.Errorf("RTT channel must be 0..255")
	}
	switch r.Backend {
	case RTTBackendNative:
		if r.Probe != "jlink" || r.Executable != "" || r.Interface != "" || r.Target != "" {
			return errors.New("J-Link 直连仅接受 J-Link 探针，不能指定外部程序或脚本")
		}
		if r.Transport != "swd" && r.Transport != "jtag" {
			return errors.New("请选择 SWD 或 JTAG")
		}
		if r.SpeedKHz < 100 || r.SpeedKHz > 50000 {
			return errors.New("J-Link 速度应为 100–50000 kHz")
		}
		if r.ProbeSerial != "" {
			if sn, err := strconv.ParseUint(r.ProbeSerial, 10, 32); err != nil || sn == 0 || len(r.ProbeSerial) > 10 {
				return errors.New("J-Link 序列号应为 1–4294967295 的十进制整数")
			}
		}
	case "segger":
		return fmt.Errorf("旧版 RTT 连接方式已停用，请核对芯片型号后另存 USB 直连方案")
	case RTTBackendSocket:
		return nil
	case RTTBackendJLink:
		if host != "127.0.0.1" {
			return fmt.Errorf("bundled RTT backend listens on 127.0.0.1")
		}
		if _, ok := probeDrivers[r.Probe]; !ok {
			return fmt.Errorf("probe must be jlink, stlink or cmsis-dap")
		}
		if r.Transport != "swd" && r.Transport != "jtag" {
			return fmt.Errorf("transport must be swd or jtag")
		}
		if r.SpeedKHz < 100 || r.SpeedKHz > 100000 {
			return fmt.Errorf("adapter speed must be 100..100000 kHz")
		}
	case RTTBackendOpenOCD:
		if host != "127.0.0.1" {
			return fmt.Errorf("managed RTT listens on 127.0.0.1")
		}
		if r.Executable == "" || r.Interface == "" || r.Target == "" {
			return fmt.Errorf("OpenOCD executable, interface .cfg and target .cfg required")
		}
	default:
		return fmt.Errorf("unknown RTT backend %q", r.Backend)
	}
	if r.ProbeSerial != "" && !probeSerialPattern.MatchString(r.ProbeSerial) {
		return fmt.Errorf("invalid probe serial")
	}
	_, _, err := r.searchRange()
	return err
}

// RTTArgs builds the OpenOCD command line. The bundled backend declares the
// adapter and a generic Cortex-M access port inline; the caller-supplied backend
// loads explicit .cfg files. Both share the RTT setup and server tail.
func RTTArgs(c Config) []string {
	_, port, _ := net.SplitHostPort(c.Address) // validated before launch
	r := c.RTT
	args := []string{"-c", "gdb port disabled; telnet port disabled; tcl port disabled; bindto 127.0.0.1"}
	target := "chip.cpu "
	if r.Backend == RTTBackendOpenOCD {
		// Target scripts own the core name. Upstream 0.12 also supports
		// the global RTT command on the currently selected target.
		target = ""
		args = append(args, "-f", r.Interface)
		if r.ProbeSerial != "" {
			args = append(args, "-c", "adapter serial "+r.ProbeSerial)
		}
		args = append(args, "-f", r.Target)
	} else {
		args = append(args, "-c", "adapter driver "+probeDrivers[r.Probe])
		if r.ProbeSerial != "" {
			args = append(args, "-c", "adapter serial "+r.ProbeSerial)
		}
		bus := r.Transport
		if r.Probe == "stlink" {
			bus = "dapdirect_" + bus
		}
		args = append(args, "-c", "transport select "+bus)
		args = append(args, "-c", fmt.Sprintf("adapter speed %d", r.SpeedKHz))
		if r.Transport == "jtag" {
			args = append(args, "-c", "jtag newtap chip cpu -irlen 4 -expected-id 0")
		} else {
			args = append(args, "-c", "swd newdap chip cpu")
		}
		args = append(args, "-c", "dap create chip.dap -chain-position chip.cpu")
		args = append(args, "-c", "target create chip.cpu cortex_m -dap chip.dap")
	}
	args = append(args, "-c", "init")
	address, size, _ := r.searchRange() // validated by Open
	// OpenOCD 0.12 returns success from "rtt start" even when no block was
	// found. "rtt channels" must succeed before exposing a usable server.
	setup := fmt.Sprintf("%srtt setup %s %d {%s}", target, address, size, rttID)
	server := fmt.Sprintf("rtt server start %s %d", port, r.Channel)
	return append(args, "-c", strings.Join([]string{setup, target + "rtt start", target + "rtt channels", server}, "; "))
}

// diagnosticWriter retains 8 KiB. Driver messages are separate from target bytes.
type diagnosticWriter struct {
	mu      sync.Mutex
	tail    string
	written uint64
	report  func(Status)
}

func (d *diagnosticWriter) Write(b []byte) (int, error) {
	const limit = 8 << 10
	chunk := string(b[max(0, len(b)-limit):])
	d.mu.Lock()
	// A pipe read can end in the middle of "Target halted". Include only
	// the unfinished line, so a later unrelated line cannot replay a reset.
	prefix := d.tail[strings.LastIndexByte(d.tail, '\n')+1:]
	d.written += uint64(len(b))
	d.tail += chunk
	d.tail = d.tail[max(0, len(d.tail)-limit):]
	d.mu.Unlock()
	s := prefix + chunk
	var status Status
	for line := range strings.SplitAfterSeq(s[max(0, len(s)-limit):], "\n") {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "halt") || strings.Contains(lower, "reset") ||
			strings.Contains(lower, "error") || strings.Contains(lower, "rtt") ||
			strings.Contains(lower, "resum") || strings.Contains(lower, "running") {
			status.Target = strings.TrimSpace(line)
			// Only complete diagnostics can cut a capture. A split pipe write
			// must not trigger twice, nor should "reset_config" at startup.
			if strings.HasSuffix(line, "\n") && resetDiagnostic.MatchString(line) {
				status.TargetReset = true
			}
		}
	}
	if status.Target != "" {
		d.report(status)
	}
	return len(b), nil
}
func (d *diagnosticWriter) snapshot() (string, uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tail, d.written
}
func (d *diagnosticWriter) text() string { tail, _ := d.snapshot(); return tail }

type rttLink struct {
	Link
	cancel   context.CancelFunc
	process  *backendProcess
	diag     *diagnosticWriter
	reported atomic.Pointer[rttReport]
	once     sync.Once
	err      error
}

// Read and Close share one report for the lifetime of this backend.
type rttReport struct {
	final   bool // process result already claimed
	written uint64
}
type backendProcess struct {
	done     chan struct{}
	err      error
	killSent bool // written by Cmd.Cancel, read only after Cmd.Wait
}

func (p *backendProcess) failure() error {
	if p.err != nil && !p.stopped() {
		return fmt.Errorf("OpenOCD exited: %w", p.err)
	}
	return nil
}

// A successful Kill can race a natural exit. Cmd.Wait returns the bare
// context error when Cancel succeeded but the child exited with code 0.
// Preserve real exit errors and any additional diagnostics.
func (p *backendProcess) stopped() bool {
	if !p.killSent {
		return false
	}
	if p.err == context.Canceled {
		return true
	}
	var exit *exec.ExitError
	if !errors.As(p.err, &exit) {
		return false
	}
	if runtime.GOOS == "windows" {
		return exit.ExitCode() == 1
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	return ok && status.Signal() == os.Kill
}

func (r *rttLink) Close() error { return r.close(false) }

// CloseAfterWriteFailure keeps backend diagnostics even if closing the socket
// interrupts Read with net.ErrClosed and the backend needs to be killed.
func (r *rttLink) CloseAfterWriteFailure() error { return r.close(true) }

func (r *rttLink) close(writeFailed bool) error {
	r.once.Do(func() {
		r.err = r.Link.Close()
		r.cancel()
		<-r.process.done
		failure := r.process.failure()
		// A manual stop with no failed read or backend crash has nothing
		// to report. A concurrent Read may still report its own socket error.
		if !writeFailed && failure == nil && r.reported.Load() == nil {
			return
		}
		// Claim all remaining evidence only after Wait drains the pipes.
		// Read may have timed out, or may still be preparing its report.
		prev := r.reported.Swap(&rttReport{final: true})
		if prev != nil && prev.final {
			return
		}
		r.err = errors.Join(r.err, failure)
		tail, written := r.diag.snapshot()
		if prev == nil {
			if tail != "" {
				r.err = errors.Join(r.err, fmt.Errorf("RTT diagnostics: %s", tail))
			}
			return
		}
		// Count bytes instead of matching text: the tail can roll over
		// or repeat exactly while the diagnostic pipe drains.
		if n := min(written-prev.written, uint64(len(tail))); n > 0 {
			r.err = errors.Join(r.err, fmt.Errorf("RTT late diagnostics: %s", tail[len(tail)-int(n):]))
		}
	})
	return r.err
}

// findOpenOCD resolves the backend executable: explicit path, environment
// override, embedded copy, sibling of this executable, then PATH.
func findOpenOCD(explicit string) (string, error) {
	if explicit == "" {
		explicit = os.Getenv("WIREPEEK_OPENOCD")
	}
	if explicit != "" {
		path, err := exec.LookPath(explicit)
		if err != nil {
			return "", fmt.Errorf("OpenOCD %q: %w", explicit, err)
		}
		return path, nil
	}
	if path, err := bundledOpenOCD(); err != nil {
		return "", fmt.Errorf("OpenOCD cache: %w", err)
	} else if path != "" {
		return path, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate wirepeek: %w", err)
	}
	candidate := filepath.Join(filepath.Dir(exe), openocdName())
	if _, err := os.Stat(candidate); err == nil {
		return exec.LookPath(candidate)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return exec.LookPath(openocdName())
}

func openRTT(ctx context.Context, c Config, report func(Status)) (Link, error) {
	if c.RTT.Backend == RTTBackendNative {
		return openNative(ctx, c)
	}
	if c.RTT.Backend == RTTBackendSocket {
		return dial(ctx, c)
	}
	var explicit string
	if c.RTT.Backend == RTTBackendOpenOCD {
		explicit = c.RTT.Executable
	}
	executable, err := findOpenOCD(explicit)
	if err != nil {
		return nil, err
	}
	// Reserve a local port for this launch only. Reconnects and saved profiles
	// retain the empty address. Reject occupied fixed ports before spawning.
	if c.Address == "" {
		c.Address = "127.0.0.1:0"
	}
	probe, err := net.Listen("tcp4", c.Address)
	if err != nil {
		return nil, err
	}
	c.Address = probe.Addr().String()
	if err = probe.Close(); err != nil {
		return nil, err
	}
	// The startup select owns cancellation until dial succeeds. Once the
	// link is live, Close owns process termination, including manual stops.
	// This keeps an intentional kill distinct from a backend crash.
	procCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	cmd := exec.CommandContext(procCtx, executable, RTTArgs(c)...)
	cmd.WaitDelay = 2 * time.Second
	process := &backendProcess{done: make(chan struct{})}
	kill := cmd.Cancel
	cmd.Cancel = func() error {
		err := kill()
		process.killSent = err == nil
		return err
	}
	hideProcess(cmd)
	diag := &diagnosticWriter{report: report}
	cmd.Stdout = diag
	cmd.Stderr = diag
	if err = cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	go func() { process.err = cmd.Wait(); close(process.done) }()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var last error
	for {
		select {
		case <-ctx.Done():
			cancel()
			<-process.done
			return nil, ctx.Err()
		case <-process.done:
			cancel()
			return nil, fmt.Errorf("OpenOCD exited (%v): %s", process.err, diag.text())
		case <-timer.C:
			cancel()
			<-process.done
			return nil, errors.Join(fmt.Errorf("RTT_STARTUP_TIMEOUT after 10s: %s", diag.text()), last)
		case <-tick.C:
			tryCtx, stop := context.WithTimeout(ctx, 250*time.Millisecond)
			link, err := dial(tryCtx, c)
			stop()
			if err != nil {
				last = err
				continue
			}
			r := &rttLink{Link: link, cancel: cancel, process: process, diag: diag}
			// A backend exit closes its socket; Read then reports the retained diagnostics.
			return r, nil
		}
	}
}
func (r *rttLink) Read(b []byte) (int, error) {
	n, err := r.Link.Read(b)
	if err != nil && !errors.Is(err, net.ErrClosed) {
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		var result rttReport
		select {
		case <-r.process.done:
			result.final = true
		case <-timer.C:
		}
		tail, written := r.diag.snapshot()
		result.written = written
		if !r.reported.CompareAndSwap(nil, &result) {
			return n, fmt.Errorf("RTT: %w", err)
		}
		if result.final {
			err = errors.Join(err, r.process.failure())
		}
		return n, fmt.Errorf("RTT: %w; %s", err, tail)
	}
	return n, err
}
