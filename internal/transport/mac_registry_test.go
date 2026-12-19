package transport

import (
	"strings"
	"testing"
)

const macClient = `<dict><key>IOObjectClass</key><string>IOSerialBSDClient</string>
<key>IODialinDevice</key><string>/dev/tty.bridge</string>
<key>IOCalloutDevice</key><string>/dev/cu.bridge</string></dict>`

func macTree(kind, fields, children string) string {
	return "<dict><key>IORegistryEntryChildren</key><array>" + children +
		"</array><key>IOObjectClass</key><string>" + kind + "</string>" + fields + "</dict>"
}

func macRegistry(children string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><array>` + children + `</array></plist>`)
}

const macDeviceFields = `<key>idVendor</key><integer>4292</integer>
<key>idProduct</key><integer>60000</integer>
<key>USB Product Name</key><string>A &amp; B</string>
<key>USB Serial Number</key><string>board-82E4</string>
<key>Other</key><dict><key>USB Serial Number</key><string>wrong</string></dict>`

func macDevice(children string) string {
	return macTree("IOUSBHostDevice", macDeviceFields, children)
}

func macInterface(number string, children string) string {
	return macTree("IOUSBHostInterface", "<key>bInterfaceNumber</key><integer>"+number+"</integer>", children)
}

func TestMacPassiveAliasesAndInterfaces(t *testing.T) {
	names := []string{"/dev/cu.bridge", "/dev/tty.bridge", "/dev/cu.second", "/dev/cu.unknown"}
	a := macInterface("0", macTree("Driver", "", macClient))
	b := macInterface("10", strings.ReplaceAll(macClient, "bridge", "second"))
	got := macPortDetails(macRegistry(macDevice(a+b)), names)
	if len(got) != 3 {
		t.Fatal(got)
	}
	for i, name := range names[:3] {
		p := got[name]
		p.Name = name
		p.clean()
		if p.VID != "10C4" || p.PID != "EA60" || p.Product != "A & B" || p.Serial != "board-82E4" || p.Interface != []string{"00", "00", "0A"}[i] || p.Binding != "" {
			t.Fatalf("bad passive description: %+v", p)
		}
		if _, err := BindSerial(name, []PortInfo{p}); err == nil {
			t.Fatal("description authorized binding")
		}
	}
}

func TestMacPassiveAmbiguityAndLimits(t *testing.T) {
	names := []string{"/dev/cu.bridge"}
	good := macDevice(macInterface("0", macClient))
	nested := macTree("IOUSBHostDevice", "", macInterface("1", macClient))
	deep := macClient
	for range 50 {
		deep = macTree("driver", "", deep)
	}
	for label, data := range map[string][]byte{
		"deep unrelated property":    macRegistry(strings.Replace(good, "<key>Other</key>", "<key>ignored</key>"+strings.Repeat("<array>", 64)+strings.Repeat("</array>", 64)+"<key>Other</key>", 1)),
		"interface vendor conflict":  macRegistry(macDevice(macTree("IOUSBHostInterface", "<key>idVendor</key><integer>999</integer><key>bInterfaceNumber</key><integer>1</integer>", macClient))),
		"interface product conflict": macRegistry(macDevice(macTree("IOUSBHostInterface", "<key>idProduct</key><integer>2</integer><key>bInterfaceNumber</key><integer>0</integer>", macClient))),
		"missing device":             macRegistry(macInterface("1", macClient)),
		"hub fallback":               macRegistry(macDevice(macInterface("1", nested))),
		"conflicting owners":         macRegistry(good + strings.Replace(good, "board-82E4", "other", 1)),
		"invalid number":             macRegistry(macDevice(macInterface("256", macClient))),
		"duplicate id":               macRegistry(macTree("IOUSBHostDevice", macDeviceFields+"<key>idVendor</key><integer>1</integer>", macInterface("0", macClient))),
		"truncated":                  macRegistry(good)[:len(macRegistry(good))-3],
		"trailing":                   append(macRegistry(good), macRegistry(good)...),
		"too deep":                   macRegistry(macDevice(macInterface("1", deep))),
		"oversize":                   macRegistry(good + strings.Repeat(" ", (4<<20)+1)),
	} {
		if got := macPortDetails(data, names); len(got) != 0 {
			t.Errorf("%s: %+v", label, got)
		}
	}
}

func TestMacPassiveNoSerialOrForeignPath(t *testing.T) {
	d := macTree("IOUSBHostDevice", strings.Replace(macDeviceFields, "board-82E4", "", 1), macInterface("1", macClient))
	got := macPortDetails(macRegistry(d), []string{"/dev/cu.bridge"})
	if len(got) != 1 || got["/dev/cu.bridge"].Serial != "" || got["/dev/cu.bridge"].Product == "" {
		t.Fatal(got)
	}
	if got := macPortDetails(macRegistry(d), []string{"/dev/cu.other"}); len(got) != 0 {
		t.Fatal(got)
	}
}

func FuzzMacPassive(f *testing.F) {
	f.Add(macRegistry(macDevice(macInterface("0", macClient))))
	f.Add([]byte("<plist><array><dict>"))
	f.Fuzz(func(t *testing.T, data []byte) {
		const name = "/dev/cu.bridge"
		for path, p := range macPortDetails(data, []string{name}) {
			p.clean()
			if path != name || !p.DisplayOnly || p.Binding != "" {
				t.Fatal("unexpected registry authority")
			}
		}
	})
}
