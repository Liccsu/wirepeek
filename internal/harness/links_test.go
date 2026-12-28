package harness

import (
	"context"
	"errors"
	"io"
	"net"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestNativeRTTInline(t *testing.T) {
	in := LinkOptions{Kind: "rtt", RTT: &probe{Backend: "native", Probe: "jlink", Transport: "swd", SpeedKHz: 4000, Device: "STM32F103C8"}}
	if c, err := in.config(); err != nil || c.Address != "" || c.KeepAliveSeconds != 0 || c.Metadata()["search_address"] != "" {
		t.Fatalf("%+v: %v", c, err)
	}
	in.RTT.ExactAddress, in.RTT.SearchAddress = true, "0x20000400"
	if c, err := in.config(); err != nil || !c.RTT.ExactAddress || c.RTT.Device != "STM32F103C8" {
		t.Fatalf("%+v: %v", c, err)
	}
	keepalive := 15
	in.KeepAliveSeconds = &keepalive
	if _, err := in.config(); err == nil {
		t.Fatal("accepted TCP keepalive")
	}
	in.KeepAliveSeconds = nil
	in.RTT.Device = ""
	if _, err := in.config(); err == nil {
		t.Fatal("accepted manual mode without target")
	}
}

func TestRTTInlineDetection(t *testing.T) {
	in := LinkOptions{Kind: "rtt", RTT: &probe{Backend: "jlink", Probe: "jlink", Transport: "swd", SpeedKHz: 4000, Device: "GD32F307ZG"}}
	c, err := in.config()
	if err != nil || c.Address != "" || c.Metadata()["search_size"] != "98304" {
		t.Fatalf("%+v: %v", c, err)
	}
	in.RTT.ExactAddress, in.RTT.SearchAddress = true, "0x20012000"
	if _, err := in.config(); err == nil {
		t.Fatal("conflicting RTT modes accepted")
	}
	in.RTT.Device = ""
	if c, err := in.config(); err != nil || !c.RTT.ExactAddress || c.RTT.SearchAddress != "0x20012000" {
		t.Fatalf("%+v: %v", c, err)
	}
}

func listen(t *testing.T) *net.TCPListener {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	})
	return l
}

func accept(t *testing.T, l *net.TCPListener) net.Conn {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	if err := l.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestHarnessTCPAndRTT(t *testing.T) {
	for _, kind := range []string{"tcp-client", "rtt"} {
		t.Run(kind, func(t *testing.T) {
			l := listen(t)
			f := start(t, options(t))
			link := fields{"kind": kind, "address": l.Addr().String(), "keepAliveSeconds": 0}
			if kind == "rtt" {
				link["rtt"] = fields{"backend": "socket"}
			}
			f.fail("reconnect", nil, "NO_LINK")
			f.call("save_profile", fields{"name": "bench", "config": link, "mode": "hex", "ending": "raw"})
			f.fail("save_profile", fields{"name": "bench", "config": link, "mode": "hex", "ending": "raw"}, "PROFILE_EXISTS")
			f.fail("connect", fields{"profile": "bench", "kind": kind}, "mutually exclusive")
			status := f.call("connect", fields{"profile": "bench"})
			if status["status"].(fields)["state"] != "CONNECTED" || status["config"].(fields)["keepAliveSeconds"] != float64(0) {
				t.Fatal(status)
			}
			peer := accept(t, l)
			f.fail("connect", link, "LINK_BUSY")
			f.call("delete_profile", fields{"name": "bench"})
			f.fail("delete_profile", fields{"name": "bench"}, "PROFILE_NOT_FOUND")
			f.fail("set_signals", fields{"dtr": true, "rts": true}, "serial port")
			f.call("set_reconnect", fields{"enabled": true})
			f.call("set_reconnect", fields{"enabled": false})
			if _, err := io.WriteString(peer, "ACK stale\n> "); err != nil {
				t.Fatal(err)
			}
			f.call("wait_for_log", fields{"text": "> "})
			// Never emit bytes if the expectation fails validation.
			args := fields{"mode": "ascii", "data": "PING", "ending": "crlf", "expect": fields{"text": "[", "regex": true}}
			f.fail("send_and_wait", args, "error parsing regexp")
			args["expect"] = fields{"text": "ACK", "timeoutMs": -1}
			f.fail("send_and_wait", args, "timeoutMs")
			args["expect"] = fields{"text": "ACK", "timeoutMs": 35}
			f.fail("send_and_wait", args, "sent 6 bytes, no retransmission: WAIT_TIMEOUT")
			var first [6]byte
			if _, err := io.ReadFull(peer, first[:]); err != nil || string(first[:]) != "PING\r\n" {
				t.Fatal(first, err)
			}
			sent := f.call("send", fields{"mode": "hex", "ending": "raw", "data": "00 ff"})
			var raw [2]byte
			if _, err := io.ReadFull(peer, raw[:]); err != nil || raw != [2]byte{0, 255} {
				t.Fatal(raw, err)
			}
			if _, err := peer.Write([]byte{0xfe, 10, 0, 255}); err != nil {
				t.Fatal(err)
			}
			if err := peer.Close(); err != nil {
				t.Fatal(err)
			}
			state := f.call("wait_for_state", fields{"state": "DISCONNECTED"})["status"].(fields)
			if !strings.Contains(state["error"].(string), "EOF") {
				t.Fatal(state)
			}
			reply := f.call("wait_for_log", fields{"cursor": sent["cursor"], "text": "fe 0a 00 ff", "hex": true})
			if reply["matchedHex"] != "fe0a00ff" {
				t.Fatal(reply)
			}
			f.fail("wait_for_log", fields{"cursor": sent["cursor"], "text": "missing"}, "DISCONNECTED:")
			f.call("reconnect", nil)
			accept(t, l)
			f.fail("wait_for_log", fields{"cursor": sent["cursor"], "text": "missing"}, "CURSOR_EXPIRED")
			f.call("disconnect", nil)
		})
	}
}

func TestHarnessServerAndSocketErrors(t *testing.T) {
	f := start(t, options(t))
	l := listen(t)
	addr := l.Addr().String()
	config := fields{"kind": "tcp-server", "address": addr, "reconnectMs": 100}
	f.fail("connect", config, "EADDRINUSE")
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	r := f.call("reconnect", nil)
	if r["status"].(fields)["state"] != "LISTENING" {
		t.Fatal(r)
	}
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	f.call("wait_for_state", fields{"state": "CONNECTED"})
	f.fail("set_reconnect", fields{"enabled": false}, "自动重新监听")
	if _, err := io.WriteString(conn, "HardFault\n"); err != nil {
		t.Fatal(err)
	}
	f.call("wait_for_capture", fields{"onTrigger": true})
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	f.fail("wait_for_capture", fields{"requireComplete": true}, "CAPTURE_TRUNCATED")
	f.call("wait_for_state", fields{"state": "LISTENING"})
	f.call("disconnect", nil)
	f.fail("connect", fields{"kind": "tcp-client", "address": addr}, "ECONNREFUSED")
	f.fail("send", fields{"mode": "ascii", "data": "tx", "ending": "lf"}, "DISCONNECTED")
}

type mockSerial struct {
	net.Conn
	dtr, rts bool
	fail     bool
}

func (m *mockSerial) SetDTR(v bool) error { m.dtr = v; return nil }
func (m *mockSerial) SetRTS(v bool) error {
	if m.fail {
		return syscall.EBUSY
	}
	m.rts = v
	return nil
}

func TestHarnessModemControlAndPartialErrors(t *testing.T) {
	o := options(t)
	port := "/dev/null"
	if runtime.GOOS == "windows" {
		port = "COM7"
	}
	a, b := net.Pipe()
	defer b.Close()
	line := &mockSerial{Conn: a}
	o.Engine = engine.NewWithOpen(func(_ context.Context, c transport.Config, _ func(transport.Status)) (transport.Link, error) {
		if c.Port != port || c.Baud != 921600 || c.Parity != "none" || c.DataBits != 8 || c.StopBits != "1" {
			return nil, errors.New("wrong serial setup")
		}
		return line, nil
	})
	t.Cleanup(o.Engine.Close)
	f := start(t, o)
	f.fail("connect", fields{"kind": "serial", "port": port}, "baud")
	f.call("connect", fields{"kind": "serial", "port": port, "baud": 921600})
	f.call("set_signals", fields{"dtr": true, "rts": true})
	if !line.dtr || !line.rts {
		t.Fatal("signals not set")
	}
	line.fail = true
	f.fail("set_signals", fields{"dtr": false, "rts": false}, "RTS:")
	config := f.call("get_connection_status", nil)["config"].(fields)
	if config["dtr"] != false || config["rts"] != true {
		t.Fatal(config)
	}
	f.call("disconnect", nil)
}

func TestNoExternallySuppliedDebugger(t *testing.T) {
	f := start(t, options(t))
	f.fail("connect", fields{"kind": "rtt", "address": "127.0.0.1:19021", "rtt": fields{"backend": "openocd"}}, "existing OpenOCD profile")
	f.fail("connect", fields{"kind": "rtt", "address": "127.0.0.1:19021", "rtt": fields{"backend": "socket", "channel": 1}}, "external RTT service")
	f.fail("connect", fields{"kind": "rtt", "address": "127.0.0.1:19021", "rtt": fields{"backend": "socket", "executable": "arbitrary"}}, "executable")
	f.fail("connect", fields{"kind": "tcp-client"}, "host:port")
	f.fail("connect", fields{"kind": "serial", "port": "", "baud": 9600}, "serial port")
}

func TestIndependentSendEncoding(t *testing.T) {
	l := listen(t)
	f := start(t, options(t))
	link := fields{"kind": "tcp-client", "address": l.Addr().String(), "receiveEncoding": "gbk"}
	f.call("save_profile", fields{"name": "tx", "config": link, "mode": "gb18030", "ending": "raw"})
	f.call("connect", fields{"profile": "tx"})
	conn := accept(t, l)
	f.fail("send", fields{"mode": "gbk", "data": "🧪", "ending": "lf"}, "sent 0 bytes")
	for _, v := range []struct{ mode, data, want string }{
		{"ascii", "中", "中"}, {"gbk", "中", "\xd6\xd0"}, {"gb18030", "🧪", "\x95\x30\xe2\x38"}, {"hex", "FF 00", "\xff\x00"},
	} {
		f.call("send", fields{"mode": v.mode, "data": v.data, "ending": "raw"})
		b := make([]byte, len(v.want))
		if _, err := io.ReadFull(conn, b); err != nil || string(b) != v.want {
			t.Fatalf("%s got %x: %v", v.mode, b, err)
		}
	}
}
