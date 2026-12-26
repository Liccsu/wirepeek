package harness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/transport"
)

// External OpenOCD programs and Tcl scripts can only originate in a
// preconfigured workspace profile, never in an MCP request.
type probe struct {
	Backend       string `json:"backend" jsonschema:"native for direct J-Link on Windows x64, jlink for OpenOCD USB or socket for an existing RTT service"`
	Probe         string `json:"probe,omitempty" jsonschema:"jlink, stlink or cmsis-dap"`
	Transport     string `json:"transport,omitempty" jsonschema:"swd or jtag"`
	SpeedKHz      int    `json:"speedKhz,omitempty"`
	ProbeSerial   string `json:"probeSerial,omitempty"`
	Device        string `json:"device,omitempty" jsonschema:"GD32F307ZG, STM32F103C8, STM32F103CB, STM32F103VE or STM32F103ZE. Required for native, including manual ranges. For OpenOCD omit device for manual ranges."`
	ExactAddress  bool   `json:"exactAddress,omitempty" jsonschema:"Use searchAddress as the control block address, omit searchSize."`
	SearchAddress string `json:"searchAddress,omitempty" jsonschema:"RAM start covering the SEGGER RTT control block"`
	SearchSize    int    `json:"searchSize,omitempty"`
	Channel       int    `json:"channel,omitempty"`
}

type LinkOptions struct {
	ReceiveEncoding    string `json:"receiveEncoding,omitempty" jsonschema:"Receive text only: utf-8 (default), gbk, gb18030"`
	TimedCapture       *bool  `json:"timedCapture,omitempty" jsonschema:"Capture by host receive time (2 s before and 1 s after) instead of line count. Live links only."`
	Kind               string `json:"kind,omitempty" jsonschema:"serial, tcp-client, tcp-server or rtt"`
	Address            string `json:"address,omitempty" jsonschema:"Required host:port for TCP and socket RTT. Omit for native J-Link or automatic OpenOCD port."`
	Port               string `json:"port,omitempty" jsonschema:"Serial port name or /dev device path"`
	Baud               int    `json:"baud,omitempty" jsonschema:"Required for serial, 1..12000000"`
	DataBits           int    `json:"dataBits,omitempty" jsonschema:"Serial 5..8, default 8"`
	Parity             string `json:"parity,omitempty" jsonschema:"none (default), even, odd, mark or space"`
	StopBits           string `json:"stopBits,omitempty" jsonschema:"1 (default), 1.5 or 2"`
	DTR                bool   `json:"dtr,omitempty"`
	RTS                bool   `json:"rts,omitempty"`
	Reconnect          bool   `json:"reconnect,omitempty"`
	ReconnectMS        int    `json:"reconnectMs,omitempty" jsonschema:"100..60000, default 1500"`
	KeepAliveSeconds   *int   `json:"keepAliveSeconds,omitempty" jsonschema:"TCP 0..3600, default 15. Zero disables."`
	IdleTimeoutSeconds int    `json:"idleTimeoutSeconds,omitempty" jsonschema:"0 disables; maximum 86400"`
	RTT                *probe `json:"rtt,omitempty"`
}

func (in LinkOptions) config() (transport.Config, error) {
	c := transport.Config{ReceiveEncoding: in.ReceiveEncoding, TimedCapture: in.TimedCapture != nil && *in.TimedCapture, Kind: in.Kind, Address: in.Address, Port: in.Port, Baud: in.Baud, DataBits: in.DataBits, Parity: in.Parity, StopBits: in.StopBits,
		DTR: in.DTR, RTS: in.RTS, Reconnect: in.Reconnect, ReconnectMS: in.ReconnectMS, IdleTimeoutSeconds: in.IdleTimeoutSeconds}
	if c.ReconnectMS == 0 {
		c.ReconnectMS = 1500
	}
	if c.Kind == "serial" {
		if c.Address != "" || in.KeepAliveSeconds != nil {
			return c, fmt.Errorf("serial uses port, not a network address or keepalive")
		}
		if c.DataBits == 0 {
			c.DataBits = 8
		}
		if c.Parity == "" {
			c.Parity = "none"
		}
		if c.StopBits == "" {
			c.StopBits = "1"
		}
	} else {
		if c.Port != "" || c.Baud != 0 || c.DataBits != 0 || c.Parity != "" || c.StopBits != "" || c.DTR || c.RTS {
			return c, fmt.Errorf("serial fields require kind=serial")
		}
		c.KeepAliveSeconds = 15
		if in.KeepAliveSeconds != nil {
			c.KeepAliveSeconds = *in.KeepAliveSeconds
		}
	}
	if r := in.RTT; r != nil {
		if c.Kind != "rtt" {
			return c, fmt.Errorf("rtt options require kind=rtt")
		}
		if r.Backend == transport.RTTBackendNative {
			if in.KeepAliveSeconds != nil && *in.KeepAliveSeconds != 0 {
				return c, fmt.Errorf("native J-Link does not use TCP keepalive")
			}
			c.KeepAliveSeconds = 0
		}
		if r.Backend == transport.RTTBackendOpenOCD {
			return c, fmt.Errorf("use an existing OpenOCD profile")
		}
		if r.Backend == transport.RTTBackendSocket && *r != (probe{Backend: transport.RTTBackendSocket}) {
			return c, fmt.Errorf("socket mode uses probe and channel configured by the external RTT service")
		}
		c.RTT = transport.RTTConfig{Backend: r.Backend, Probe: r.Probe, Transport: r.Transport, SpeedKHz: r.SpeedKHz,
			ProbeSerial: r.ProbeSerial, Device: r.Device, ExactAddress: r.ExactAddress,
			SearchAddress: r.SearchAddress, SearchSize: r.SearchSize, Channel: r.Channel}
	}
	return c, c.Validate()
}

type connectInput struct {
	LinkOptions
	Profile   string `json:"profile,omitempty" jsonschema:"Name from get_settings. Supply instead of all link fields."`
	TimeoutMS int    `json:"timeoutMs,omitempty" jsonschema:"Wait for CONNECTED or LISTENING, default 12000"`
}

func (s *service) resolve(in connectInput) (transport.Config, error) {
	if in.Profile == "" {
		return in.config()
	}
	if in.LinkOptions != (LinkOptions{}) {
		return transport.Config{}, fmt.Errorf("profile and inline connection fields are mutually exclusive")
	}
	for _, p := range s.Settings().Profiles {
		if p.Name == in.Profile {
			return p.Config, nil
		}
	}
	return transport.Config{}, fmt.Errorf("PROFILE_NOT_FOUND: %q", in.Profile)
}

// The MCP marker cannot be reused as a valid key or silently decoded as
// an unbound configuration. Never expose a stable device digest to readers.
func publicConfig(c transport.Config) transport.Config {
	if c.SerialBinding != "" {
		c.SerialBinding = "bound"
	}
	return c
}

func (s *service) status(v engine.View) fields {
	result := fields{"status": v.Status, "recording": v.Recording, "stats": v.Frame.Stats, "readOnly": s.ReadOnly, "desktop": s.View != nil, "root": s.Root}
	if c, ok := s.Engine.Configuration(); ok {
		result["config"] = publicConfig(c)
	}
	return result
}

// Unix serial drivers accept file names. Only real character devices under
// /dev are eligible. Windows openSerial enforces the COM name grammar.
func checkSerial(c transport.Config) error {
	if c.Kind != "serial" || runtime.GOOS == "windows" {
		return nil
	}
	path, err := filepath.EvalSymlinks(c.Port)
	if err != nil {
		return fmt.Errorf("serial: %s", transport.Describe(err))
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("serial: %s", transport.Describe(err))
	}
	if !strings.HasPrefix(path, "/dev/") || info.Mode()&os.ModeCharDevice == 0 {
		return fmt.Errorf("serial requires a character device under /dev")
	}
	return nil
}

func (s *service) open(ctx context.Context, c transport.Config, ms int, replace bool) (any, error) {
	if !s.opening.TryLock() {
		return nil, fmt.Errorf("LINK_BUSY: connect or import in progress")
	}
	defer s.opening.Unlock()
	ctx, cancel, err := withTimeout(ctx, ms, 12000)
	if err != nil {
		return nil, err
	}
	defer cancel()
	if err := checkSerial(c); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.Engine.Open(c, replace); err != nil {
		return nil, err
	}
	s.changed(Link)
	return s.wait(ctx, func(v engine.View) (any, bool, error) {
		switch v.Status.State {
		case "CONNECTED", "LISTENING":
			return s.status(v), true, nil
		case "DISCONNECTED":
			if v.Status.RetryAt != 0 {
				return nil, false, fmt.Errorf("DISCONNECTED: %s (retry scheduled at %d)", v.Status.Error, v.Status.RetryAt)
			}
			return nil, false, fmt.Errorf("DISCONNECTED: %s %s", v.Status.Endpoint, v.Status.Error)
		}
		return nil, false, nil
	})
}

type waitStateInput struct {
	State     string `json:"state" jsonschema:"CONNECTED, DISCONNECTED, LISTENING, CONNECTING or IMPORTING"`
	TimeoutMS int    `json:"timeoutMs,omitempty"`
}

func (s *service) links() {
	tool(s, "list_ports", "List serial port candidates. Listing does not guarantee availability or device identity.", read, func(_ context.Context, _ empty) (any, error) {
		ports, err := transport.Ports()
		return fields{"ports": ports}, err
	})
	tool(s, "get_connection_status", "Read actual link state, last requested configuration, OS errors, retry time, recording, RX/TX counters and file root.", read, func(_ context.Context, _ empty) (any, error) {
		return s.status(s.current()), nil
	})
	tool(s, "wait_for_state", "Wait up to timeoutMs (default 5000, maximum 120000) for a link state. Check retryAt on disconnect.", read, func(ctx context.Context, in waitStateInput) (any, error) {
		switch in.State {
		case "CONNECTED", "DISCONNECTED", "LISTENING", "CONNECTING", "IMPORTING":
		default:
			return nil, fmt.Errorf("unknown state %q", in.State)
		}
		ctx, cancel, err := withTimeout(ctx, in.TimeoutMS, 5000)
		if err != nil {
			return nil, err
		}
		defer cancel()
		return s.wait(ctx, func(v engine.View) (any, bool, error) {
			if v.Status.State == in.State {
				return s.status(v), true, nil
			}
			return nil, false, nil
		})
	})
	tool(s, "connect", "Open an idle terminal via profile or kind with explicit endpoint. Returns on CONNECTED or LISTENING. On timeout inspect status before retrying.", device, func(ctx context.Context, in connectInput) (any, error) {
		c, err := s.resolve(in)
		if err != nil {
			return nil, err
		}
		return s.open(ctx, c, in.TimeoutMS, false)
	})
	tool(s, "reconnect", "Restart the last requested link, including failed dials. Interrupts an active connection.", device, func(ctx context.Context, in struct {
		TimeoutMS int `json:"timeoutMs,omitempty"`
	}) (any, error) {
		c, ok := s.Engine.Configuration()
		if !ok {
			return nil, fmt.Errorf("NO_LINK: connect first")
		}
		if s.current().Status.State == "IMPORTING" {
			return nil, fmt.Errorf("LINK_BUSY: IMPORTING")
		}
		return s.open(ctx, c, in.TimeoutMS, true)
	})
	tool(s, "disconnect", "Close the link, stop listening, retrying or importing. Flush pending lines. Recording stays open until stop_recording.", device, func(_ context.Context, _ empty) (any, error) {
		s.Engine.Disconnect()
		return s.status(s.current()), nil
	})
	tool(s, "set_reconnect", "Toggle automatic retries on a live serial, TCP client or RTT link.", device, func(_ context.Context, in struct {
		Enabled bool `json:"enabled"`
	}) (any, error) {
		if err := s.Engine.SetReconnect(in.Enabled); err != nil {
			return nil, err
		}
		s.changed(Policy)
		return s.status(s.current()), nil
	})
	tool(s, "set_signals", "Apply both DTR and RTS to the active serial device. Can reset a board.", device, func(_ context.Context, in struct {
		DTR bool `json:"dtr"`
		RTS bool `json:"rts"`
	}) (any, error) {
		err := s.Engine.SetSignals(in.DTR, in.RTS)
		s.changed(Policy)
		return s.status(s.current()), err
	})
}
