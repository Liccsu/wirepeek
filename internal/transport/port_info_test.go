package transport

import "testing"

func TestWindowsUSBIdentity(t *testing.T) {
	for _, tc := range []struct{ id, parent, serial, iface string }{
		{"USB\\VID_10C4&PID_EA60\\board-82E4", "", "board-82E4", ""},
		{"USB\\VID_10C4&PID_EA60\\5&abc&0&3", "", "", ""},
		{"USB\\VID_10C4&PID_EA60&MI_01\\6&abc", "USB\\VID_10C4&PID_EA60\\A", "A", "01"},
		{"USB\\VID_10C4&PID_EA60&MI_02\\6&abc", "USB\\VID_10C4&PID_EA61\\A", "", "02"},
		{"USB\\VID_10C4&PID_EA60&MI_02\\6&abc", "USB\\VID_10C4&PID_EA60\\5&bbb", "", "02"},
		{"FTDIBUS\\VID_10C4+PID_EA60+ABC\\0000", "", "ABC", ""},
	} {
		p := windowsUSB(tc.id, tc.parent)
		if p.VID != "10C4" || p.PID != "EA60" || p.Serial != tc.serial || p.Interface != tc.iface {
			t.Errorf("%s: %+v", tc.id, p)
		}
	}
	if p := windowsUSB("ROOT\\VID_10C4&PID_EA60\\fake", ""); p != (PortInfo{}) {
		t.Fatal(p)
	}
}

func TestPortInfoSanitize(t *testing.T) {
	p := PortInfo{Name: "COM7", Product: "bad\ntext\u202e", Serial: "abc\x00def", VID: "abcd", PID: "07ge", Interface: "ff"}
	p.clean()
	if p.Name != "COM7" || p.Serial != "" || p.Product != "" || p.VID != "ABCD" || p.PID != "" || p.Interface != "FF" {
		t.Fatal(p)
	}
}
