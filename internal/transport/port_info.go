package transport

import (
	"regexp"
	"strings"
	"unicode"
)

// PortInfo is a best-effort desktop snapshot, never authorization to open a port.
// The MCP port list deliberately exposes names only.
type PortInfo struct {
	DisplayOnly bool          `json:"displayOnly,omitempty"`
	Binding     SerialBinding `json:"binding,omitempty"`
	Name        string        `json:"name"`
	Product     string        `json:"product,omitempty"`
	VID         string        `json:"vid,omitempty"`
	PID         string        `json:"pid,omitempty"`
	Serial      string        `json:"serial,omitempty"`
	Interface   string        `json:"interface,omitempty"`
}

func PortDetails() ([]PortInfo, error) {
	names, err := Ports()
	if err != nil {
		return nil, err
	}
	details := portMetadata(names)
	ports := make([]PortInfo, 0, len(names))
	for _, name := range names {
		p := details[name]
		p.Name = name
		p.clean()
		ports = append(ports, p)
	}
	return ports, nil
}

// Reject malformed or overlong USB strings instead of truncating identities.
func descriptor(s string) string {
	if len(s) > 512 || strings.TrimSpace(s) != s {
		return ""
	}
	for _, r := range s {
		if !unicode.IsPrint(r) || r == unicode.ReplacementChar {
			return ""
		}
	}
	return s
}

func hexID(s string, width int) string {
	if len(s) != width {
		return ""
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return ""
		}
	}
	return strings.ToUpper(s)
}

func (p *PortInfo) clean() {
	p.Product = descriptor(p.Product)
	p.Serial = descriptor(p.Serial)
	p.VID = hexID(p.VID, 4)
	p.PID = hexID(p.PID, 4)
	iface := p.Interface
	p.Interface = hexID(iface, 2)
	p.Binding = p.comparisonKey()
	if iface != "" && p.Interface == "" {
		p.Binding = ""
		p.Serial = ""
	}
}

var usbInstance = regexp.MustCompile(`(?i)^USB\\VID_([0-9A-F]{4})&PID_([0-9A-F]{4})(?:&MI_([0-9A-F]{2}))?\\([^\\]+)$`)
var ftdiInstance = regexp.MustCompile(`(?i)^FTDIBUS\\VID_([0-9A-F]{4})\+PID_([0-9A-F]{4})\+([^+\\]+)\\[0-9]+$`)

// Windows synthesizes location-based IDs containing '&' for devices without
// serial numbers. Composite interfaces use the matching USB parent's serial.
func windowsUSB(id, parent string) PortInfo {
	var p PortInfo
	if m := usbInstance.FindStringSubmatch(id); m != nil {
		p.VID, p.PID, p.Interface = m[1], m[2], m[3]
		if p.Interface != "" {
			m = usbInstance.FindStringSubmatch(parent)
			if m == nil || m[3] != "" || !strings.EqualFold(m[1], p.VID) || !strings.EqualFold(m[2], p.PID) {
				return p
			}
		}
		p.Serial = m[4]
	} else if m := ftdiInstance.FindStringSubmatch(id); m != nil {
		p.VID, p.PID, p.Serial = m[1], m[2], m[3]
	}
	if strings.Contains(p.Serial, "&") {
		p.Serial = ""
	}
	return p
}
