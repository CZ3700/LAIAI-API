//go:build windows

package server

import (
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32DLL              = syscall.NewLazyDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32DLL.NewProc("GlobalMemoryStatusEx")
	procGetDiskFreeSpaceExW  = kernel32DLL.NewProc("GetDiskFreeSpaceExW")
	procGetSystemTimes       = kernel32DLL.NewProc("GetSystemTimes")
	procGetTickCount64       = kernel32DLL.NewProc("GetTickCount64")
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func fileTimeToUint64(ft syscall.Filetime) uint64 {
	return (uint64(ft.HighDateTime) << 32) | uint64(ft.LowDateTime)
}

func collectOSResourceMetrics(prev *hostCPUSample, procMemFallback uint64) osResourceMetrics {
	now := time.Now().UTC()
	cores := float64(max(1, runtime.NumCPU()))
	out := osResourceMetrics{
		HostCPUCores:      cores,
		ContainerCPUCores: cores,
	}

	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r != 0 && ms.TotalPhys > 0 {
		out.HostMemTotalBytes = ms.TotalPhys
		if ms.TotalPhys >= ms.AvailPhys {
			out.HostMemUsedBytes = ms.TotalPhys - ms.AvailPhys
		}
		out.HostMemPercent = clampPercent(float64(out.HostMemUsedBytes) * 100.0 / float64(out.HostMemTotalBytes))
		out.ContainerMemTotal = out.HostMemTotalBytes
		out.ContainerMemUsed = out.HostMemUsedBytes
		out.ContainerMemPercent = out.HostMemPercent
	} else {
		out.HostMemTotalBytes = max(procMemFallback, uint64(8)<<30)
		out.HostMemUsedBytes = procMemFallback
		out.HostMemPercent = clampPercent(float64(out.HostMemUsedBytes) * 100.0 / float64(out.HostMemTotalBytes))
		out.ContainerMemTotal = out.HostMemTotalBytes
		out.ContainerMemUsed = out.HostMemUsedBytes
		out.ContainerMemPercent = out.HostMemPercent
	}

	var availBytes, totalBytes, freeBytes uint64
	if pathPtr, err := syscall.UTF16PtrFromString("."); err == nil {
		if r, _, _ := procGetDiskFreeSpaceExW.Call(
			uintptr(unsafe.Pointer(pathPtr)),
			uintptr(unsafe.Pointer(&availBytes)),
			uintptr(unsafe.Pointer(&totalBytes)),
			uintptr(unsafe.Pointer(&freeBytes)),
		); r != 0 && totalBytes > 0 {
			out.DiskTotalBytes = totalBytes
			if totalBytes >= freeBytes {
				out.DiskUsedBytes = totalBytes - freeBytes
			}
			out.DiskPercent = clampPercent(float64(out.DiskUsedBytes) * 100.0 / float64(out.DiskTotalBytes))
		}
	}

	var idleFT, kernelFT, userFT syscall.Filetime
	if r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idleFT)),
		uintptr(unsafe.Pointer(&kernelFT)),
		uintptr(unsafe.Pointer(&userFT)),
	); r != 0 {
		idle := fileTimeToUint64(idleFT)
		total := fileTimeToUint64(kernelFT) + fileTimeToUint64(userFT)
		if prev != nil && !prev.at.IsZero() && total > prev.totTicks && idle >= prev.idleTicks {
			dTot := total - prev.totTicks
			dIdle := idle - prev.idleTicks
			if dTot > dIdle {
				out.HostCPUPercent = clampPercent(float64(dTot-dIdle) * 100.0 / float64(dTot))
			}
		}
		if prev != nil {
			prev.at = now
			prev.idleTicks = idle
			prev.totTicks = total
		}
	}
	out.ContainerCPUPercent = out.HostCPUPercent

	if r, _, _ := procGetTickCount64.Call(); r > 0 {
		uptime := time.Duration(r) * time.Millisecond
		out.HostStartedAt = now.Add(-uptime).Format(time.RFC3339)
	}
	return out
}
