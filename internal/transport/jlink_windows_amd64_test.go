package transport

import "testing"

func TestJLinkUSBIDs(t *testing.T) {
	if !jlinkInterface(`USB\VID_1366&PID_FFFF\unit`).Unsupported ||
		jlinkInterface(`USB\VID_1366&PID_0105&MI_00\unit`).Unsupported {
		t.Fatal("unexpected libjaylink device support")
	}
	if !vendorInterface([]string{`USB\Class_ff&SubClass_ff`}) ||
		vendorInterface([]string{`USB\COMPOSITE`, `USB\Class_02&SubClass_02`}) {
		t.Fatal("incorrect vendor-specific interface detection")
	}
	for instance, want := range map[string]string{
		`USB\VID_1366&PID_0101\123456`:                  "VID_1366&PID_0101",
		`usb\vid_1366&pid_10af&mi_00\7&249e140e&0&0000`: "VID_1366&PID_10AF&MI_00",
		`USB\VID_0483&PID_3748\123456`:                  "",
		`USB\VID_1366&PID_0000xx\123456`:                "",
	} {
		if got := jlinkInterface(instance).ID; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestJLinkUSBWindows(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if report := CheckJLinkUSB(false); report.AccessError != "" || len(report.Devices) != 0 {
		t.Fatalf("passive check touched libusb: %+v", report)
	}
	// Exercise setupapi, DLL lookup and the real libusb ABI twice on the Windows runner.
	// No hardware is required for enumeration. A physical probe may be inaccessible.
	for range 2 {
		report := CheckJLinkUSB(true)
		if report.EnumerationError != "" || report.AccessError != "" {
			t.Fatalf("USB test failed: %+v", report)
		}
	}
}
