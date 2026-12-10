//go:build !windows

package server

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func detectContainerEnv() bool {
	for _, p := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return true
	}
	for _, cg := range []string{"/proc/1/cgroup", "/proc/self/cgroup"} {
		if b, err := os.ReadFile(cg); err == nil {
			s := string(b)
			if strings.Contains(s, "docker") || strings.Contains(s, "containerd") ||
				strings.Contains(s, "kubepods") || strings.Contains(s, "podman") {
				return true
			}
		}
	}
	return false
}

func readFirstUint64(path string) (uint64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	s := strings.TrimSpace(string(b))
	if s == "" || s == "max" {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func readProcMemInfo() (totalBytes, usedBytes uint64, ok bool) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	var totalKB, availKB, freeKB, buffersKB, cachedKB uint64
	var hasAvail bool
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB = v
		case "MemAvailable:":
			availKB = v
			hasAvail = true
		case "MemFree:":
			freeKB = v
		case "Buffers:":
			buffersKB = v
		case "Cached:":
			cachedKB = v
		}
	}
	if totalKB == 0 {
		return 0, 0, false
	}
	if !hasAvail {
		availKB = freeKB + buffersKB + cachedKB
	}
	if availKB > totalKB {
		availKB = totalKB
	}
	return totalKB * 1024, (totalKB - availKB) * 1024, true
}

func readProcCPUStat() (idleTicks, totTicks uint64, ok bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return 0, 0, false
		}
		for i := 1; i < len(fields); i++ {
			v, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				return 0, 0, false
			}
			totTicks += v
			if i == 4 || i == 5 {
				idleTicks += v
			}
		}
		return idleTicks, totTicks, true
	}
	return 0, 0, false
}

func readCgroupCPUQuota() (float64, bool) {
	if b, err := os.ReadFile("/sys/fs/cgroup/cpu.max"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) >= 2 && fields[0] != "max" {
			q, e1 := strconv.ParseFloat(fields[0], 64)
			p, e2 := strconv.ParseFloat(fields[1], 64)
			if e1 == nil && e2 == nil && q > 0 && p > 0 {
				return q / p, true
			}
		}
	}
	if qRaw, e1 := readFirstUint64("/sys/fs/cgroup/cpu/cpu.cfs_quota_us"); e1 {
		if pRaw, e2 := readFirstUint64("/sys/fs/cgroup/cpu/cpu.cfs_period_us"); e2 && pRaw > 0 {
			return float64(qRaw) / float64(pRaw), true
		}
	}
	return 0, false
}

func readCgroupCPUUsageNs() (uint64, bool) {
	if b, err := os.ReadFile("/sys/fs/cgroup/cpu.stat"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == "usage_usec" {
				if usec, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
					return usec * 1000, true
				}
			}
		}
	}
	if ns, ok := readFirstUint64("/sys/fs/cgroup/cpuacct/cpuacct.usage"); ok {
		return ns, true
	}
	return 0, false
}

func readCgroupMemory() (limit, used uint64, hasLimit bool) {
	if cur, ok := readFirstUint64("/sys/fs/cgroup/memory.current"); ok {
		used = cur
		if maxLim, hasMax := readFirstUint64("/sys/fs/cgroup/memory.max"); hasMax && maxLim > 0 && maxLim < (uint64(1)<<60) {
			return maxLim, used, true
		}
		return 0, used, false
	}
	if cur, ok := readFirstUint64("/sys/fs/cgroup/memory/memory.usage_in_bytes"); ok {
		used = cur
		if maxLim, hasMax := readFirstUint64("/sys/fs/cgroup/memory/memory.limit_in_bytes"); hasMax && maxLim > 0 && maxLim < (uint64(1)<<60) {
			return maxLim, used, true
		}
		return 0, used, false
	}
	return 0, 0, false
}

func collectOSResourceMetrics(prev *hostCPUSample, procMemFallback uint64) osResourceMetrics {
	now := time.Now().UTC()
	cores := float64(max(1, runtime.NumCPU()))
	out := osResourceMetrics{
		IsDocker:          detectContainerEnv(),
		HostCPUCores:      cores,
		ContainerCPUCores: cores,
	}

	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) > 0 {
			if sec, err := strconv.ParseFloat(fields[0], 64); err == nil && sec > 0 {
				out.HostStartedAt = now.Add(-time.Duration(sec * float64(time.Second))).Format(time.RFC3339)
			}
		}
	}

	if totMem, usedMem, ok := readProcMemInfo(); ok && totMem > 0 {
		out.HostMemTotalBytes = totMem
		out.HostMemUsedBytes = usedMem
		out.HostMemPercent = clampPercent(float64(usedMem) * 100.0 / float64(totMem))
	} else {
		out.HostMemTotalBytes = max(procMemFallback, uint64(8)<<30)
		out.HostMemUsedBytes = procMemFallback
		out.HostMemPercent = clampPercent(float64(procMemFallback) * 100.0 / float64(out.HostMemTotalBytes))
	}

	var st syscall.Statfs_t
	if err := syscall.Statfs(".", &st); err == nil && st.Blocks > 0 && st.Bsize > 0 {
		out.DiskTotalBytes = uint64(st.Blocks) * uint64(st.Bsize)
		free := uint64(st.Bavail) * uint64(st.Bsize)
		if out.DiskTotalBytes >= free {
			out.DiskUsedBytes = out.DiskTotalBytes - free
		}
		out.DiskPercent = clampPercent(float64(out.DiskUsedBytes) * 100.0 / float64(out.DiskTotalBytes))
	}

	idle, tot, hasStat := readProcCPUStat()
	cgNs, hasCgCPU := readCgroupCPUUsageNs()
	if prev != nil && !prev.at.IsZero() {
		if hasStat && tot > prev.totTicks && idle >= prev.idleTicks {
			dTot := tot - prev.totTicks
			dIdle := idle - prev.idleTicks
			if dTot > dIdle {
				out.HostCPUPercent = clampPercent(float64(dTot-dIdle) * 100.0 / float64(dTot))
			}
		}
	}

	out.ContainerMemTotal = out.HostMemTotalBytes
	out.ContainerMemUsed = out.HostMemUsedBytes
	out.ContainerMemPercent = out.HostMemPercent
	out.ContainerCPUPercent = out.HostCPUPercent

	if quota, ok := readCgroupCPUQuota(); ok && quota > 0 {
		q := mathRound2(quota)
		out.ContainerCPUQuota = &q
		out.ContainerCPUCores = quota
	}
	if out.IsDocker && prev != nil && !prev.at.IsZero() && hasCgCPU && cgNs > prev.cgUsageNs {
		dt := now.Sub(prev.at).Seconds()
		if dt > 0 && out.ContainerCPUCores > 0 {
			usedCores := float64(cgNs-prev.cgUsageNs) / 1e9 / dt
			out.ContainerCPUPercent = clampPercent(usedCores * 100.0 / out.ContainerCPUCores)
		}
	}
	if lim, cur, hasLim := readCgroupMemory(); cur > 0 {
		out.ContainerMemUsed = cur
		if hasLim && lim > 0 {
			out.ContainerMemLimit = &lim
			out.ContainerMemTotal = lim
		}
		if out.ContainerMemTotal > 0 {
			out.ContainerMemPercent = clampPercent(float64(out.ContainerMemUsed) * 100.0 / float64(out.ContainerMemTotal))
		}
	}

	if prev != nil {
		prev.at = now
		prev.idleTicks = idle
		prev.totTicks = tot
		prev.cgUsageNs = cgNs
	}
	return out
}

func mathRound2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}
