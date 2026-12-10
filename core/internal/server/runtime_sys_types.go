package server

import (
	"math"
	"time"
)

type hostCPUSample struct {
	at        time.Time
	idleTicks uint64
	totTicks  uint64
	cgUsageNs uint64
}

type osResourceMetrics struct {
	IsDocker            bool
	HostStartedAt       string
	HostCPUCores        float64
	HostCPUPercent      float64
	HostMemTotalBytes   uint64
	HostMemUsedBytes    uint64
	HostMemPercent      float64
	ContainerCPUCores   float64
	ContainerCPUQuota   *float64
	ContainerCPUPercent float64
	ContainerMemLimit   *uint64
	ContainerMemTotal   uint64
	ContainerMemUsed    uint64
	ContainerMemPercent float64
	DiskTotalBytes      uint64
	DiskUsedBytes       uint64
	DiskPercent         float64
}

func clampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return math.Round(v*10) / 10
}
