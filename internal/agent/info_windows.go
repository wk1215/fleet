//go:build windows

package agent

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"

	"fleet/internal/proto"
)

var (
	modKernel32              = syscall.NewLazyDLL("kernel32.dll")
	procGetTickCount64       = modKernel32.NewProc("GetTickCount64")
	procGlobalMemoryStatusEx = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetDiskFreeSpaceExW  = modKernel32.NewProc("GetDiskFreeSpaceExW")
)

type memoryStatusEx struct {
	length               uint32
	memoryLoad           uint32
	totalPhys            uint64
	availPhys            uint64
	totalPageFile        uint64
	availPageFile        uint64
	totalVirtual         uint64
	availVirtual         uint64
	availExtendedVirtual uint64
}

func fillPlatform(in *proto.Info, root string) {
	if ms, _, _ := procGetTickCount64.Call(); ms > 0 {
		in.UptimeSec = int64(ms / 1000)
	}
	var m memoryStatusEx
	m.length = uint32(unsafe.Sizeof(m))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m))); r != 0 {
		in.MemTotal = m.totalPhys
		if m.totalPhys > m.availPhys {
			in.MemUsed = m.totalPhys - m.availPhys
		}
		in.SwapTotal = m.totalPageFile
		if m.totalPageFile > m.availPageFile {
			in.SwapUsed = m.totalPageFile - m.availPageFile
		}
	}
	vol := filepath.VolumeName(root)
	if vol == "" {
		vol = "C:"
	}
	p, err := syscall.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return
	}
	var freeAvail, total, totalFree uint64
	if r, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	); r != 0 {
		in.DiskTotal = total
		in.DiskFree = freeAvail
	}
	in.Platform, in.Kernel = windowsVersion()
}

// windowsVersion reads the exact Windows release, e.g.
// "Windows 11 Pro 23H2 (22631.4890)" or "Windows Server 2022 Datacenter 21H2 (20348.3207)".
func windowsVersion() (platform, kernel string) {
	platform = "Windows"
	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
		registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return platform, ""
	}
	defer k.Close()
	product, _, _ := k.GetStringValue("ProductName")
	display, _, _ := k.GetStringValue("DisplayVersion")
	build, _, _ := k.GetStringValue("CurrentBuildNumber")
	if build == "" {
		build, _, _ = k.GetStringValue("CurrentBuild")
	}
	ubr, _, _ := k.GetIntegerValue("UBR")
	major, _, _ := k.GetIntegerValue("CurrentMajorVersionNumber")
	minor, _, _ := k.GetIntegerValue("CurrentMinorVersionNumber")
	if product == "" {
		product = "Windows"
	}
	// Windows 11 still reports "Windows 10 ..." as ProductName for compatibility.
	if b, err := strconv.Atoi(build); err == nil && b >= 22000 && strings.HasPrefix(product, "Windows 10") {
		product = strings.Replace(product, "Windows 10", "Windows 11", 1)
	}
	parts := []string{product}
	if display != "" {
		parts = append(parts, display)
	}
	if build != "" {
		b := build
		if ubr > 0 {
			b += "." + strconv.FormatUint(ubr, 10)
		}
		parts = append(parts, "("+b+")")
		if major == 0 {
			major = 10
		}
		kernel = fmt.Sprintf("%d.%d.%s", major, minor, build)
	}
	return strings.Join(parts, " "), kernel
}
