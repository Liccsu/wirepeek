package transport

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func portMetadata(names []string) map[string]PortInfo {
	result := make(map[string]PortInfo)
	classes, _ := windows.SetupDiClassGuidsFromNameEx("Ports", "")
	for _, class := range classes {
		set, err := windows.SetupDiGetClassDevsEx(&class, "", 0, windows.DIGCF_PRESENT, 0, "")
		if err != nil {
			continue
		}
		readPortClass(set, result)
		set.Close()
	}
	return result
}

func readPortClass(set windows.DevInfo, result map[string]PortInfo) {
	// DEVPKEY_Device_Parent (devpkey.h).
	parentKey := windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID{Data1: 0x4340a6c5, Data2: 0x93fa, Data3: 0x4706, Data4: [8]byte{0x97, 0x2c, 0x7b, 0x64, 0x80, 0x08, 0xa5, 0xa7}}, PID: 8}
	for i := 0; ; i++ {
		dev, err := set.EnumDeviceInfo(i)
		if err != nil {
			return
		}
		h, err := set.OpenDevRegKey(dev, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DEV, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		key := registry.Key(h)
		name, _, err := key.GetStringValue("PortName")
		key.Close()
		if err != nil || name == "" {
			continue
		}
		if _, duplicate := result[name]; duplicate {
			result[name] = PortInfo{}
			continue
		}
		id, _ := set.DeviceInstanceID(dev)
		parent, _ := windows.SetupDiGetDeviceProperty(set, dev, &parentKey)
		parentID, _ := parent.(string)
		p := windowsUSB(id, parentID)
		product, _ := set.DeviceRegistryProperty(dev, windows.SPDRP_DEVICEDESC)
		p.Product, _ = product.(string)
		result[name] = p
	}
}
