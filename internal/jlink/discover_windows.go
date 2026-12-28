package jlink

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type installRoots struct {
	segger, keil, programs, system []string
}

// Discover only enumerates installed communication libraries. It never opens
// the probe, loads a library or consults the process DLL search path.
func Discover() []string {
	var roots installRoots
	for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
		lookup := func(key, name string) string {
			k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE|view)
			if err != nil {
				return ""
			}
			defer k.Close()
			value, _, _ := k.GetStringValue(name)
			return strings.Trim(strings.TrimSpace(value), "\"")
		}
		roots.segger = append(roots.segger, lookup("SOFTWARE\\SEGGER\\J-Link", "InstallPath"))
		roots.keil = append(roots.keil, lookup("SOFTWARE\\Keil\\Products\\MDK", "Path"))
	}
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFilesX64, windows.FOLDERID_ProgramFilesX86} {
		if dir, err := windows.KnownFolderPath(id, 0); err == nil {
			roots.programs = append(roots.programs, dir)
		}
	}
	if dir, err := windows.GetSystemDirectory(); err == nil {
		roots.system = append(roots.system, dir)
	}
	if dir, err := windows.GetWindowsDirectory(); err == nil {
		roots.system = append(roots.system, filepath.Join(dir, "SysWOW64"))
	}
	return discoverInstalled(roots)
}

// Reject shares, device namespaces, drive-relative paths and junctions, even
// when a local installation directory redirects to a network volume.
func localInstallDir(dir string) bool {
	vol := filepath.VolumeName(dir)
	if !filepath.IsAbs(dir) || len(vol) != 2 || vol[1] != ':' {
		return false
	}
	root := vol + "\\"
	name, err := windows.UTF16PtrFromString(root)
	if err != nil || windows.GetDriveType(name) != windows.DRIVE_FIXED {
		return false
	}
	dir = filepath.Clean(dir)
	if dir == root {
		return false
	}
	for _, part := range strings.Split(dir[len(root):], "\\") {
		root = filepath.Join(root, part)
		fi, err := os.Lstat(root)
		if err != nil || !fi.IsDir() || fi.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return false
		}
	}
	return true
}

// Match JLink, JLink_V810a and JLink V8.10a, excluding unrelated packages.
var linkFolder = regexp.MustCompile("(?i)^jlink(?:[ _-]?v?([0-9]{1,2})[.]?([0-9]{2})([a-z]?))?$")

func discoverInstalled(roots installRoots) []string {
	var dirs []string
	dirs = append(dirs, roots.segger...)
	for _, base := range roots.programs {
		dir := filepath.Join(base, "SEGGER")
		if !localInstallDir(dir) {
			continue
		}
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if entry.IsDir() && linkFolder.MatchString(entry.Name()) {
				dirs = append(dirs, filepath.Join(dir, entry.Name()))
			}
		}
	}
	for _, base := range roots.keil {
		// Some MDK registrations already point to the ARM directory.
		if !strings.EqualFold(filepath.Base(filepath.Clean(base)), "ARM") {
			base = filepath.Join(base, "ARM")
		}
		dirs = append(dirs, filepath.Join(base, "Segger"))
	}
	dirs = append(dirs, roots.system...)
	type candidate struct {
		dir     string
		version int
	}
	var installed []candidate
	seen := make(map[string]bool)
	for _, dir := range dirs {
		dir = filepath.Clean(dir)
		key := strings.ToLower(dir)
		if seen[key] || !localInstallDir(dir) {
			continue
		}
		seen[key] = true
		var version int
		if m := linkFolder.FindStringSubmatch(filepath.Base(dir)); m != nil && m[1] != "" {
			v, _ := strconv.Atoi(m[1] + m[2])
			version = v << 8
			if m[3] != "" {
				version += int(strings.ToLower(m[3])[0])
			}
		}
		installed = append(installed, candidate{dir, version})
	}
	slices.SortStableFunc(installed, func(a, b candidate) int { return b.version - a.version })
	var paths []string
	for _, name := range []string{"JLink_x64.dll", "JLinkARM.dll"} {
		for _, entry := range installed {
			path := filepath.Join(entry.dir, name)
			if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
				paths = append(paths, path)
			}
		}
	}
	return paths
}
