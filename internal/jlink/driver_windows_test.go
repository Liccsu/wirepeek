package jlink

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Exercise the cdecl ABI through Go callbacks, including pointer-width
// differences on 386. No hardware or installed J-Link DLL is opened.
type fakeJLink struct {
	commands                                              []string
	serial, tif, speed                                    uintptr
	probes, part, target, emu, upCount, downCount, stopRC int32
	connects, starts, stops, closes, writes               int
	reject                                                map[string]string
	unknown, failOpen                                     bool
	readRC                                                int32
	tx                                                    []byte
}

func testDriver() (*nativeDriver, *fakeJLink) {
	f := &fakeJLink{probes: 1, part: 1, target: 1, emu: 1, upCount: 1, downCount: 1}
	cb := syscall.NewCallbackCDecl

	openError := []byte("probe busy\x00")
	api := map[string]uintptr{
		"JLINKARM_EMU_GetList": cb(func(mask, a, b uintptr) uintptr {
			if mask != 1 || a != 0 || b != 0 {
				f.unknown = true
			}
			return uintptr(f.probes)
		}),
		"JLINKARM_EMU_SelectByUSBSN": cb(func(id uintptr) uintptr { f.serial = id; return 0 }),
		"JLINKARM_SelectUSB":         cb(func(index uintptr) uintptr { return index }),
		"JLINKARM_OpenEx": cb(func(a, b uintptr) uintptr {
			if f.failOpen {
				return uintptr(unsafe.Pointer(&openError[0]))
			}
			return 0
		}),
		"JLINKARM_Close": cb(func() uintptr { f.closes++; return 0 }),
		"JLINKARM_ExecCommand": cb(func(in, out *byte, size uintptr) uintptr {
			cmd := windows.BytePtrToString(in)
			f.commands = append(f.commands, cmd)
			if msg, rejected := f.reject[cmd]; rejected {
				copy(unsafe.Slice(out, size), msg)
				return 1
			}
			if size == 0 || *out != 0 {
				f.unknown = true
			}
			return 0
		}),
		"JLINKARM_DEVICE_GetIndex": cb(func(model *byte) uintptr {
			if windows.BytePtrToString(model) != "GD32F307ZG" {
				f.unknown = true
			}
			return uintptr(f.part)
		}),
		"JLINKARM_TIF_Select":      cb(func(v uintptr) uintptr { f.tif = v; return 0 }),
		"JLINKARM_SetSpeed":        cb(func(v uintptr) uintptr { f.speed = v; return 0 }),
		"JLINKARM_Connect":         cb(func() uintptr { f.connects++; return 0 }),
		"JLINKARM_EMU_IsConnected": cb(func() uintptr { return uintptr(f.emu) }),
		"JLINKARM_IsConnected":     cb(func() uintptr { return uintptr(f.target) }),
		"JLINK_RTTERMINAL_Control": cb(func(op uintptr, data *uint32) uintptr {
			switch op {
			case rttStart:
				f.starts++
			case rttStop:
				f.stops++
				return uintptr(f.stopRC)
			case rttCount:
				if *data == up {
					return uintptr(f.upCount)
				}
				return uintptr(f.downCount)
			case rttDescriptor:
				unsafe.Slice(data, 12)[10] = 256
			default:
				f.unknown = true
			}
			return 0
		}),
		"JLINK_RTTERMINAL_Read": cb(func(ch uintptr, p *byte, n uintptr) uintptr {
			if f.readRC == 2 && n >= 2 {
				copy(unsafe.Slice(p, n), []byte{0, 0xff})
			}
			return uintptr(f.readRC)
		}),
		"JLINK_RTTERMINAL_Write": cb(func(ch uintptr, p *byte, n uintptr) uintptr {
			f.writes++
			f.tx = append(f.tx, *p)
			return 1
		}),
	}
	return &nativeDriver{api: api}, f
}

func TestNativeJLinkSession(t *testing.T) {
	cfg := Config{Device: "GD32F307ZG", Transport: "swd", SpeedKHz: 4000}
	d, f := testDriver()
	defer d.Close()
	if err := d.attach(cfg); err != nil {
		t.Fatal(err)
	}
	if f.tif != 1 || f.speed != 4000 || f.starts != 1 || f.unknown ||
		strings.Join(f.commands, ";") != "SuppressGUI = 1;DisableAutoUpdateFW;InhibitConnectRetries = 1;Device = GD32F307ZG" {
		t.Fatalf("unexpected startup %+v", f)
	}
	buf := make([]byte, 3)
	if n, err := d.Read(buf); n != 0 || err != nil {
		t.Fatalf("idle %d %v", n, err)
	}
	f.readRC = 2
	if n, err := d.Read(buf); n != 2 || err != nil || buf[0] != 0 || buf[1] != 0xff {
		t.Fatalf("binary %d %v %q", n, err, buf)
	}
	if n, err := d.Write(buf); n != len(buf) || err != nil || !bytes.Equal(f.tx, buf) || f.writes != 3 {
		t.Fatalf("partial write %d %v %q", n, err, f.tx)
	}
	f.readRC = -7
	if _, err := d.Read(buf); err == nil || !strings.Contains(err.Error(), "-7") {
		t.Fatal("negative read", err)
	}
	d.nextCheck = time.Time{}
	f.emu = 0
	if _, err := d.Read(buf); err == nil || !strings.Contains(err.Error(), "EMU_IsConnected") {
		t.Fatal("disconnect", err)
	}
	f.stopRC = -4
	if err := d.Close(); err == nil || !strings.Contains(err.Error(), "STOP (-4)") {
		t.Fatal("missing stop failure", err)
	}
	if err := d.Close(); err != nil || f.stops != 1 || f.closes != 1 {
		t.Fatalf("cleanup %v %+v", err, f)
	}
}

func TestNativeJLinkOptions(t *testing.T) {
	for _, exact := range []bool{true, false} {
		cfg := Config{Device: "GD32F307ZG", ProbeSerial: "123456789", Transport: "jtag", SpeedKHz: 1000, SearchAddress: "0x20000000", ExactAddress: exact}
		want := "SetRTTAddr 0x20000000"
		if !exact {
			cfg.SearchSize = 98304
			want = "SetRTTSearchRanges 0x20000000 0x18000"
		}
		d, f := testDriver()
		f.downCount = 0
		if err := d.attach(cfg); err != nil {
			t.Fatal(err)
		}
		if f.commands[len(f.commands)-1] != want || f.serial != 123456789 || f.tif != 0 {
			t.Fatalf("options %+v", f)
		}
		if _, err := d.Write([]byte{1}); err == nil || f.writes != 0 {
			t.Fatal("write without down channel", err)
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNativeJLinkInvalidLibrary(t *testing.T) {
	if _, err := openDriver(Config{DLL: "JLinkARM.dll"}); err == nil {
		t.Fatal("accepted relative path")
	}
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	_, err = openDriver(Config{DLL: filepath.Join(dir, "kernel32.dll")})
	if err == nil || !strings.Contains(err.Error(), "JLINKARM_ExecCommand") {
		t.Fatal("missing symbol not reported", err)
	}
}

const unknownCommandReply = "ERROR: Unknown command\r\n"

func TestNativeJLinkLegacyGUI(t *testing.T) {
	cfg := Config{Device: "GD32F307ZG", Transport: "swd", SpeedKHz: 4000}
	d, f := testDriver()
	defer d.Close()
	f.reject = map[string]string{"SuppressGUI = 1": unknownCommandReply}
	if err := d.attach(cfg); err != nil {
		t.Fatal(err)
	}
	f.readRC = 2
	if n, err := d.Read(make([]byte, 2)); err != nil || n != 2 || f.connects != 1 || f.starts != 1 || f.unknown ||
		strings.Join(f.commands, ";") != "SuppressGUI = 1;DisableAutoUpdateFW;InhibitConnectRetries = 1;Device = GD32F307ZG" {
		t.Fatalf("legacy read %d %v %+v", n, err, f)
	}
}

func TestNativeJLinkLegacyErrors(t *testing.T) {
	for _, tc := range []struct {
		cmd, msg string
		connects int
	}{
		{"SuppressGUI = 1", "ERROR: Unknown command\r\nERROR: busy", 0},
		{"DisableAutoUpdateFW", unknownCommandReply, 0},
		{"Device = GD32F307ZG", unknownCommandReply, 0},
		{"SetRTTAddr 0x20000000", unknownCommandReply, 1},
		{"SetRTTSearchRanges 0x20000000 0x1000", unknownCommandReply, 1},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			d, f := testDriver()
			defer d.Close()
			f.reject = map[string]string{"SuppressGUI = 1": unknownCommandReply}
			f.reject[tc.cmd] = tc.msg
			err := d.attach(Config{Device: "GD32F307ZG", Transport: "swd", SpeedKHz: 4000, SearchAddress: "0x20000000", SearchSize: 4096, ExactAddress: strings.HasPrefix(tc.cmd, "SetRTTAddr")})
			if err == nil || !strings.Contains(err.Error(), tc.cmd) || !strings.Contains(err.Error(), "(1) "+strings.TrimSpace(tc.msg)) ||
				f.starts != 0 || f.connects != tc.connects || (tc.cmd == "DisableAutoUpdateFW" && d.opened) {
				t.Fatalf("command failure %v %+v", err, f)
			}
		})
	}
	d, f := testDriver()
	f.reject = map[string]string{"SuppressGUI = 1": unknownCommandReply}
	f.failOpen = true
	if err := d.attach(Config{}); err == nil || !strings.Contains(err.Error(), "probe busy") || f.connects != 0 {
		t.Fatalf("lost probe error %v %+v", err, f)
	}
	d.Close()
}

func TestNativeJLinkLegacyRetries(t *testing.T) {
	for _, tc := range []struct {
		msg                        string
		accepted, confirm, connect bool
	}{
		{unknownCommandReply, false, true, false},
		{unknownCommandReply, true, false, true},
		{"ERROR: busy", true, false, false},
		{"ERROR: Unknown command\r\nprobe busy", true, false, false},
	} {
		d, f := testDriver()
		f.reject = map[string]string{"SuppressGUI = 1": unknownCommandReply, "InhibitConnectRetries = 1": tc.msg}
		err := d.attach(Config{Device: "GD32F307ZG", Transport: "swd", SpeedKHz: 4000, AllowConnectRetries: tc.accepted})
		_, confirm := errors.AsType[*retryConfirmation](err)
		if confirm != tc.confirm || (err == nil) != tc.connect || (f.connects == 1) != tc.connect || (f.starts == 1) != tc.connect ||
			err != nil && !strings.Contains(err.Error(), "InhibitConnectRetries") {
			t.Fatalf("policy %+v: %v %+v", tc, err, f)
		}
		if err := d.Close(); err != nil || f.closes != 1 {
			t.Fatalf("close %v %+v", err, f)
		}
	}
}

func TestNativeJLinkCommandError(t *testing.T) {
	d, _ := testDriver()
	d.api["JLINKARM_ExecCommand"] = syscall.NewCallbackCDecl(func(in, out *byte, size uintptr) uintptr {
		copy(unsafe.Slice(out, size), "unsupported")
		return 0
	})
	err := d.attach(Config{})
	if err == nil || !strings.Contains(err.Error(), "SuppressGUI") || !strings.Contains(err.Error(), "unsupported") || d.opened {
		t.Fatal("ignored command error", err)
	}
	d.api["JLINKARM_ExecCommand"] = syscall.NewCallbackCDecl(func(in, out *byte, size uintptr) uintptr {
		return ^uintptr(0)
	})
	if err := d.attach(Config{}); err == nil || !strings.Contains(err.Error(), "(-1)") || d.opened {
		t.Fatal("ignored failure without detail", err)
	}
}

func TestNativeJLinkFailures(t *testing.T) {
	cfg := Config{Device: "GD32F307ZG", Transport: "swd", SpeedKHz: 4000}
	d, f := testDriver()
	f.probes = 2
	if err := d.attach(cfg); err == nil || d.opened {
		t.Fatal("multiple probes", err)
	}
	f.probes = 1
	f.failOpen = true
	if err := d.attach(cfg); err == nil || !strings.Contains(err.Error(), "probe busy") {
		t.Fatal("missing DLL error", err)
	}
	if err := d.Close(); err != nil || f.closes != 1 || f.stops != 0 {
		t.Fatal("partial open cleanup", err)
	}
	f.failOpen = false
	f.part = 0
	if err := d.attach(cfg); err == nil || !strings.Contains(err.Error(), "DEVICE_GetIndex") || f.starts > 0 {
		t.Fatal("unknown device", err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	f.upCount = -2
	if err := d.waitReady(time.Now()); !errors.Is(err, errNoBlock) || !strings.Contains(err.Error(), "(-2)") {
		t.Fatal("missing control block", err)
	}
	f.upCount = 1
	d.channel = 1
	if err := d.waitReady(time.Now()); err == nil || !strings.Contains(err.Error(), "GETNUMBUF") {
		t.Fatal("invalid channel", err)
	}
}
