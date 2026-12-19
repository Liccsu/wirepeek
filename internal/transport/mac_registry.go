package transport

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// The desktop reads a bounded XML snapshot of the IOService tree. Only
// IORegistryEntryChildren establishes parentage. Nested property dictionaries
// must not contribute an identity, even if they contain familiar key names.
const macRegistryLimit = 4 << 20

type macEntry struct {
	props    map[string]string
	children []macEntry
}

type macDecoder struct {
	*xml.Decoder
	entries int
}

var errRegistry = errors.New("invalid registry snapshot")

func (d *macDecoder) next() (xml.Token, error) {
	for {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch v := t.(type) {
		case xml.CharData:
			if len(bytes.TrimSpace(v)) != 0 {
				return nil, errRegistry
			}
		case xml.StartElement, xml.EndElement:
			return t, nil
		}
	}
}

func (d *macDecoder) value() (string, error) {
	t, err := d.Token()
	if err != nil {
		return "", err
	}
	if _, ok := t.(xml.EndElement); ok {
		return "", nil
	}
	v, ok := t.(xml.CharData)
	if !ok || len(v) > 512 {
		return "", errRegistry
	}
	s := string(v)
	t, err = d.Token()
	if _, ok := t.(xml.EndElement); !ok || err != nil {
		return "", errRegistry
	}
	return s, nil
}

func (d *macDecoder) array(depth int) ([]macEntry, error) {
	if depth > 32 {
		return nil, errRegistry
	}
	var nodes []macEntry
	for {
		t, err := d.next()
		if err != nil {
			return nil, err
		}
		if _, ok := t.(xml.EndElement); ok {
			return nodes, nil
		}
		if t.(xml.StartElement).Name.Local != "dict" || d.entries >= 4096 {
			return nil, errRegistry
		}
		d.entries++
		node, err := d.entry(depth)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
	}
}

// Skip unneeded property values without accepting arbitrarily nested arrays.
func (d *macDecoder) skipProperty() error {
	for depth := 1; depth > 0; {
		token, err := d.Token()
		if err != nil {
			return err
		}
		switch token.(type) {
		case xml.StartElement:
			depth++
			if depth > 32 {
				return errRegistry
			}
		case xml.EndElement:
			depth--
		}
	}
	return nil
}

func (d *macDecoder) entry(depth int) (macEntry, error) {
	node := macEntry{props: make(map[string]string)}
	for {
		t, err := d.next()
		if err != nil {
			return node, err
		}
		if _, ok := t.(xml.EndElement); ok {
			return node, nil
		}
		if t.(xml.StartElement).Name.Local != "key" {
			return node, errRegistry
		}
		key, err := d.value()
		if err != nil {
			return node, err
		}
		t, err = d.next()
		tag, ok := t.(xml.StartElement)
		if !ok || err != nil {
			return node, errRegistry
		}
		if _, dup := node.props[key]; dup {
			return node, errRegistry
		}
		var want string
		switch key {
		case "IORegistryEntryChildren":
			if tag.Name.Local != "array" {
				return node, errRegistry
			}
			node.props[key] = ""
			node.children, err = d.array(depth + 1)
		case "IOObjectClass", "USB Product Name", "USB Serial Number", "IOCalloutDevice", "IODialinDevice":
			want = "string"
		case "idVendor", "idProduct", "bInterfaceNumber":
			want = "integer"
		default:
			err = d.skipProperty()
		}
		if err != nil {
			return node, err
		}
		if want != "" {
			if tag.Name.Local != want {
				return node, errRegistry
			}
			node.props[key], err = d.value()
			if err != nil {
				return node, err
			}
		}
	}
}

func macID(s string, bits int) string {
	n, err := strconv.ParseUint(s, 10, bits)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%0*X", bits/4, n)
}

func macPortDetails(data []byte, names []string) map[string]PortInfo {
	if len(data) > macRegistryLimit {
		return nil
	}
	d := macDecoder{Decoder: xml.NewDecoder(bytes.NewReader(data))}
	for _, want := range []string{"plist", "array"} {
		t, err := d.next()
		if start, ok := t.(xml.StartElement); err != nil || !ok || start.Name.Local != want {
			return nil
		}
	}
	roots, err := d.array(0)
	if err != nil {
		return nil
	}
	t, err := d.next()
	if _, ok := t.(xml.EndElement); !ok || err != nil {
		return nil
	}
	if _, err = d.next(); err != io.EOF {
		return nil
	}

	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[name] = true
	}
	out := make(map[string]PortInfo)
	var walk func(macEntry, PortInfo)
	walk = func(node macEntry, p PortInfo) {
		v := node.props
		switch v["IOObjectClass"] {
		case "IOUSBHostDevice", "IOUSBDevice":
			// Reset even on incomplete children. Never borrow a hub's serial.
			p = PortInfo{DisplayOnly: true, Product: v["USB Product Name"], Serial: v["USB Serial Number"],
				VID: macID(v["idVendor"], 16), PID: macID(v["idProduct"], 16)}
		case "IOUSBHostInterface", "IOUSBInterface":
			p.Interface = macID(v["bInterfaceNumber"], 8)
			if id, ok := v["idVendor"]; ok && macID(id, 16) != p.VID {
				p = PortInfo{}
			}
			if id, ok := v["idProduct"]; ok && macID(id, 16) != p.PID {
				p = PortInfo{}
			}
		case "IOSerialBSDClient":
			for key, prefix := range map[string]string{"IOCalloutDevice": "/dev/cu.", "IODialinDevice": "/dev/tty."} {
				name := v[key]
				if !wanted[name] || !strings.HasPrefix(name, prefix) {
					continue
				}
				// An incomplete or conflicting owner invalidates this path.
				if !p.DisplayOnly || p.VID == "" || p.PID == "" || p.Interface == "" {
					delete(out, name)
					wanted[name] = false
					continue
				}
				if prior, ok := out[name]; ok && prior != p {
					delete(out, name)
					wanted[name] = false
					continue
				}
				out[name] = p
			}
			return
		}
		for _, child := range node.children {
			walk(child, p)
		}
	}
	for _, root := range roots {
		walk(root, PortInfo{})
	}
	return out
}
