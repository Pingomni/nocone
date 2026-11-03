package main

import (
	"strconv"
	"syscall"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	globalMemory     = kernel32.NewProc("GlobalMemoryStatusEx")
	getDiskFreeSpace = kernel32.NewProc("GetDiskFreeSpaceExW")
	getLogicalDrives = kernel32.NewProc("GetLogicalDrives")
	getDriveType     = kernel32.NewProc("GetDriveTypeW")
)

const driveFixed = 3

type memoryStatus struct {
	length, load                          uint32
	totalPhys, availPhys, totalPage       uint64
	availPage, totalVirtual, availVirtual uint64
	availExtended                         uint64
}

func memory() []item {
	status := memoryStatus{length: uint32(unsafe.Sizeof(memoryStatus{}))}
	if ok, _, _ := globalMemory.Call(uintptr(unsafe.Pointer(&status))); ok == 0 || status.totalPhys == 0 {
		return nil
	}
	used := float64(status.load)
	return []item{{Kind: "memory", Key: "mem", Name: "Memory, from the agent", Value: &used, Unit: "%",
		Attrs: map[string]string{"total_mb": strconv.FormatUint(status.totalPhys>>20, 10)}}}
}

// Windows has no load average.
func load() []item { return nil }

func disks() []item {
	mask, _, _ := getLogicalDrives.Call()
	var out []item
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		name := string(rune('A'+i)) + ":\\\\"
		path, err := syscall.UTF16PtrFromString(name)
		if err != nil {
			continue
		}
		if kind, _, _ := getDriveType.Call(uintptr(unsafe.Pointer(path))); kind != driveFixed {
			continue
		}
		var available, total, free uint64
		if ok, _, _ := getDiskFreeSpace.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(&available)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&free))); ok == 0 || total == 0 {
			continue
		}
		used := float64(total-free) / float64(total) * 100
		out = append(out, item{Kind: "storage", Key: "disk:" + name, Name: name, Value: &used, Unit: "%",
			Attrs: map[string]string{"size_gb": strconv.FormatFloat(float64(total)/1e9, 'f', 1, 64)}})
	}
	return out
}

func services() []item {
	out, err := run("sc", "query", "type=", "service", "state=", "all")
	if err != nil {
		return nil
	}
	return parseWindowsServices(string(out))
}

func packages() []item { return nil }
