package transport

import (
	"encoding/binary"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// USBReport separates Windows enumeration from libusb access. A vendor ID is
// only a candidate, and an open handle says nothing about the target or RTT.
type USBReport struct {
	Interfaces       []USBInterface `json:"interfaces"`
	Devices          []USBAccess    `json:"devices"`
	EnumerationError string         `json:"enumerationError,omitempty"`
	AccessError      string         `json:"accessError,omitempty"`
}

type USBInterface struct {
	Unsupported     bool   `json:"unsupported,omitempty"`
	ID              string `json:"id"`
	Service         string `json:"service"`
	VendorInterface bool   `json:"vendorInterface"`
	Provider        string `json:"provider,omitempty"`
	Version         string `json:"version,omitempty"`
	INF             string `json:"inf,omitempty"`
}

// The supported PID set in the pinned Windows xPack 0.12.0-6 libjaylink.
// Other products share VID 1366. Do not open them or suggest driver changes.
func supportedJLink(pid uint16) bool {
	switch pid {
	case 0x0101, 0x0102, 0x0103, 0x0104, 0x0105, 0x0107, 0x0108,
		0x1020, 0x1024, 0x1051, 0x1055, 0x1059, 0x1060, 0x1061:
		return true
	}
	return pid >= 0x1010 && pid <= 0x1018
}

type USBAccess struct {
	PID  string `json:"pid"`
	Code int32  `json:"code"`
}

// CheckJLinkUSB never claims an interface, sends probe commands or changes
// driver bindings. Inspecting PnP alone also works while retrying a connection.
func CheckJLinkUSB(open bool) USBReport {
	var r USBReport
	if err := enumerateUSB(&r); err != nil {
		r.EnumerationError = err.Error()
	}
	if open {
		if err := testUSBAccess(&r); err != nil {
			r.AccessError = err.Error()
		}
	}
	return r
}

// Only expose VID/PID and the composite interface number, never instance
// suffixes (which may be serial numbers) or unrelated connected peripherals.
func jlinkInterface(instance string) USBInterface {
	p := windowsUSB(instance, "")
	if p.VID != "1366" {
		return USBInterface{}
	}
	id := "VID_1366&PID_" + strings.ToUpper(p.PID)
	if p.Interface != "" {
		id += "&MI_" + strings.ToUpper(p.Interface)
	}
	pid, _ := strconv.ParseUint(p.PID, 16, 16)
	return USBInterface{ID: id, Unsupported: !supportedJLink(uint16(pid))}
}

// Match libjaylink's class / subclass pair without assuming MI_00. Windows
// lists the parent, UART and mass storage as separate nodes for a composite.
func vendorInterface(ids []string) bool {
	for _, id := range ids {
		if strings.EqualFold(id, `USB\Class_FF&SubClass_FF`) {
			return true
		}
	}
	return false
}

// devpkey.h: DEVPKEY_Device_DriverVersion, DriverInfPath and DriverProvider.
// These are optional display fields, never commands or input to driver selection.
func driverDetails(set windows.DevInfo, dev *windows.DevInfoData, iface *USBInterface) {
	key := windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID{
		Data1: 0xa8b865dd, Data2: 0x2e3d, Data3: 0x4094,
		Data4: [8]byte{0xad, 0x97, 0xe5, 0x93, 0xa7, 0x0c, 0x75, 0xd6},
	}}
	read := func(id windows.DEVPROPID) string {
		key.PID = id
		v, _ := windows.SetupDiGetDeviceProperty(set, dev, &key)
		s, _ := v.(string)
		return s
	}
	iface.Version, iface.Provider = read(3), read(9)
	if inf := read(5); inf != "" {
		iface.INF = filepath.Base(inf)
	}
}

func enumerateUSB(r *USBReport) error {
	set, err := windows.SetupDiGetClassDevsEx(nil, "USB", 0, windows.DIGCF_PRESENT|windows.DIGCF_ALLCLASSES, 0, "")
	if err != nil {
		return err
	}
	defer set.Close()
	for i := 0; ; i++ {
		dev, err := set.EnumDeviceInfo(i)
		if err == windows.ERROR_NO_MORE_ITEMS {
			return nil
		}
		if err != nil {
			return err
		}
		instance, err := set.DeviceInstanceID(dev)
		if err != nil {
			r.EnumerationError = err.Error()
			continue
		}
		if iface := jlinkInterface(instance); iface.ID != "" {
			value, _ := set.DeviceRegistryProperty(dev, windows.SPDRP_SERVICE)
			iface.Service, _ = value.(string)
			compatible, _ := set.DeviceRegistryProperty(dev, windows.SPDRP_COMPATIBLEIDS)
			ids, _ := compatible.([]string)
			iface.VendorInterface = vendorInterface(ids)
			if iface.VendorInterface && !iface.Unsupported {
				driverDetails(set, dev, &iface)
			}
			r.Interfaces = append(r.Interfaces, iface)
		}
	}
}

// Use the exact x64 library shipped next to OpenOCD. All allocations and USB
// handles are released before the module is unloaded. libusb returns signed
// status codes, not Win32 last-error values.
func testUSBAccess(r *USBReport) error {
	exe, err := bundledOpenOCD()
	if err != nil {
		return err
	}
	path := filepath.Join(filepath.Dir(exe), "libusb-1.0.dll")
	if !filepath.IsAbs(path) {
		return fmt.Errorf("libusb 缓存路径无效")
	}
	dll, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		return err
	}
	defer windows.FreeLibrary(dll)
	var initUSB, exit, getList, freeList, descriptor, open, closeUSB uintptr
	for name, addr := range map[string]*uintptr{
		"init": &initUSB, "exit": &exit, "get_device_list": &getList, "free_device_list": &freeList,
		"get_device_descriptor": &descriptor, "open": &open, "close": &closeUSB,
	} {
		*addr, err = windows.GetProcAddress(dll, "libusb_"+name)
		if err != nil {
			return err
		}
	}
	var ctx uintptr
	rc, _, _ := syscall.SyscallN(initUSB, uintptr(unsafe.Pointer(&ctx)))
	if int32(rc) != 0 {
		return fmt.Errorf("libusb_init (%d)", int32(rc))
	}
	defer syscall.SyscallN(exit, ctx)
	var list *uintptr
	n, _, _ := syscall.SyscallN(getList, ctx, uintptr(unsafe.Pointer(&list)))
	if int64(n) < 0 {
		return fmt.Errorf("libusb_get_device_list (%d)", int64(n))
	}
	defer syscall.SyscallN(freeList, uintptr(unsafe.Pointer(list)), 1)
	for _, device := range unsafe.Slice(list, n) {
		// libusb_device_descriptor is 18 bytes, with host-endian VID/PID.
		var desc [18]byte
		rc, _, _ = syscall.SyscallN(descriptor, device, uintptr(unsafe.Pointer(&desc)))
		if int32(rc) != 0 {
			r.AccessError = fmt.Sprintf("libusb_get_device_descriptor (%d)", int32(rc))
			continue
		}
		if binary.LittleEndian.Uint16(desc[8:]) != 0x1366 {
			continue
		}
		pid := binary.LittleEndian.Uint16(desc[10:])
		if !supportedJLink(pid) {
			continue
		}
		var handle uintptr
		rc, _, _ = syscall.SyscallN(open, device, uintptr(unsafe.Pointer(&handle)))
		if int32(rc) == 0 {
			syscall.SyscallN(closeUSB, handle)
		}
		r.Devices = append(r.Devices, USBAccess{fmt.Sprintf("%04X", pid), int32(rc)})
	}
	return nil
}
