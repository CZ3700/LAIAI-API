package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm/clause"
)

const (
	clusterNodesRedisKey      = "laiai:cluster:nodes"
	clusterNodeDBKeyPrefix    = "cluster_node:"
	clusterHeartbeatInterval  = 5 * time.Second
	clusterNodeStaleThreshold = 20 * time.Second
	clusterNodeTTLThreshold   = 60 * time.Second
)

// ClusterNodeSnapshot represents live container/process telemetry reported by every role node.
type ClusterNodeSnapshot struct {
	InstanceName    string `json:"instance_name"`
	InstanceID      string `json:"instance_id"`
	Hostname        string `json:"hostname"`
	PID             int    `json:"pid"`
	Status          string `json:"status"`
	Role            string `json:"role"`
	ServesGateway   bool   `json:"serves_gateway"`
	ServesAdmin     bool   `json:"serves_admin"`
	RunsWorker      bool   `json:"runs_worker"`
	IsLeader        bool   `json:"is_leader"`
	IsSelf          bool   `json:"is_self"`
	IsDocker        bool   `json:"is_docker"`
	ListenAddr      string `json:"listen_addr"`
	CPU             float64 `json:"cpu_percent"`
	CPUCores        float64 `json:"cpu_cores"`
	CPUUsedCores    float64 `json:"cpu_used_cores"`
	MemoryPercent   float64 `json:"memory_percent"`
	MemoryUsed      uint64  `json:"memory_used_bytes"`
	MemoryTotal     uint64  `json:"memory_total_bytes"`
	HostCPUPercent  float64 `json:"host_cpu_percent"`
	HostCPUCores    float64 `json:"host_cpu_cores"`
	HostCPUUsed     float64 `json:"host_cpu_used_cores"`
	HostMemPercent  float64 `json:"host_memory_percent"`
	HostMemUsed     uint64  `json:"host_memory_used_bytes"`
	HostMemTotal    uint64  `json:"host_memory_total_bytes"`
	HostStartedAt   string  `json:"host_started_at,omitempty"`
	HostOS          string  `json:"host_os"`
	HostPlatform    string  `json:"host_platform"`
	DockerCPU       float64 `json:"docker_cpu_percent"`
	DockerCPUCores  float64 `json:"docker_cpu_cores"`
	DockerCPUUsed   float64 `json:"docker_cpu_used_cores"`
	DockerCPUQuota  *float64 `json:"docker_cpu_quota_cores,omitempty"`
	DockerHostCPU   float64 `json:"docker_host_cpu_percent"`
	DockerMem       float64 `json:"docker_memory_percent"`
	DockerMemUsed   uint64  `json:"docker_memory_used_bytes"`
	DockerMemTotal  uint64  `json:"docker_memory_total_bytes"`
	DockerMemLimit  *uint64 `json:"docker_memory_limit_bytes,omitempty"`
	DockerHostMem   float64 `json:"docker_host_memory_percent"`
	DiskPercent     float64 `json:"disk_percent"`
	DiskUsedBytes   uint64  `json:"disk_used_bytes"`
	DiskTotalBytes  uint64  `json:"disk_total_bytes"`
	Platform        string  `json:"platform"`
	StartedAt       string  `json:"started_at"`
	UptimeSeconds   int64   `json:"uptime_seconds"`
	GoVersion       string  `json:"go_version"`
	Goroutines      int     `json:"goroutines"`
	GoMaxProcs      int     `json:"gomaxprocs"`
	HeapAllocBytes  uint64  `json:"heap_alloc_bytes"`
	HeapSysBytes    uint64  `json:"heap_sys_bytes"`
	GoMemLimitBytes int64   `json:"gomemlimit_bytes"`
	NumGC           uint32  `json:"num_gc"`
	DBOpenConns     int     `json:"db_open_conns"`
	DBInUse         int     `json:"db_in_use"`
	DBIdle          int     `json:"db_idle"`
	DBMaxOpen       int     `json:"db_max_open"`
	LastHeartbeatAt string  `json:"last_heartbeat_at"`
	HeartbeatUnixMs int64   `json:"heartbeat_unix_ms"`
}

func sanitizeNodeToken(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		} else if b.Len() > 0 {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "node"
	}
	if len(out) > 40 {
		return out[:40]
	}
	return out
}

func (s *Server) initRuntimeIdentity(role string, opts Options) {
	host, _ := os.Hostname()
	s.hostname = cmp.Or(strings.TrimSpace(host), "localhost")
	s.instanceName = cmp.Or(
		strings.TrimSpace(opts.InstanceName),
		strings.TrimSpace(os.Getenv("LAIAI_INSTANCE_NAME")),
		s.hostname,
		"laiai-core",
	)
	s.instanceID = fmt.Sprintf("%s-%s-%d", role, sanitizeNodeToken(s.hostname), os.Getpid())

	// Take an initial CPU tick sample at startup so the first /system/about fetch yields a live delta.
	s.cpuSampleMu.Lock()
	_ = collectOSResourceMetrics(&s.lastCPUSample, 0)
	s.cpuSampleMu.Unlock()
}

func (s *Server) collectNodeSnapshot() ClusterNodeSnapshot {
	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	s.cpuSampleMu.Lock()
	osRes := collectOSResourceMetrics(&s.lastCPUSample, ms.Sys)
	s.cpuSampleMu.Unlock()

	memLimit := debug.SetMemoryLimit(-1)
	if memLimit <= 0 || memLimit == math.MaxInt64 {
		memLimit = 0
	}

	role := cmp.Or(s.role, "all")
	started := s.startedAt
	if started.IsZero() {
		started = now
	}
	uptimeSec := max(int64(0), int64(now.Sub(started).Seconds()))

	hostUsedCores := round2(osRes.HostCPUCores * (osRes.HostCPUPercent / 100.0))
	contUsedCores := round2(osRes.ContainerCPUCores * (osRes.ContainerCPUPercent / 100.0))
	var dockerHostCPU, dockerHostMem float64
	if osRes.HostCPUCores > 0 {
		dockerHostCPU = clampPercent(contUsedCores * 100.0 / osRes.HostCPUCores)
	}
	if osRes.HostMemTotalBytes > 0 {
		dockerHostMem = clampPercent(float64(osRes.ContainerMemUsed) * 100.0 / float64(osRes.HostMemTotalBytes))
	}

	var dbOpen, dbInUse, dbIdle, dbMaxOpen int
	if s.db != nil {
		if sqlDB, err := s.db.DB(); err == nil && sqlDB != nil {
			st := sqlDB.Stats()
			dbOpen = st.OpenConnections
			dbInUse = st.InUse
			dbIdle = st.Idle
			dbMaxOpen = st.MaxOpenConnections
		}
	}

	isLeader := false
	if s.isLeaderFn != nil {
		isLeader = s.isLeaderFn()
	}

	hostStarted := cmp.Or(osRes.HostStartedAt, started.Format(time.RFC3339))
	plat := runtime.GOOS + "/" + runtime.GOARCH

	return ClusterNodeSnapshot{
		InstanceName:    cmp.Or(s.instanceName, s.hostname, "laiai-core"),
		InstanceID:      cmp.Or(s.instanceID, role),
		Hostname:        s.hostname,
		PID:             os.Getpid(),
		Status:          "online",
		Role:            role,
		ServesGateway:   role == "all" || role == "gateway",
		ServesAdmin:     role == "all" || role == "admin",
		RunsWorker:      role == "all" || role == "worker",
		IsLeader:        isLeader,
		IsSelf:          true,
		IsDocker:        osRes.IsDocker,
		ListenAddr:      s.listenAddr,
		CPU:             osRes.ContainerCPUPercent,
		CPUCores:        osRes.ContainerCPUCores,
		CPUUsedCores:    contUsedCores,
		MemoryPercent:   osRes.ContainerMemPercent,
		MemoryUsed:      osRes.ContainerMemUsed,
		MemoryTotal:     osRes.ContainerMemTotal,
		HostCPUPercent:  osRes.HostCPUPercent,
		HostCPUCores:    osRes.HostCPUCores,
		HostCPUUsed:     hostUsedCores,
		HostMemPercent:  osRes.HostMemPercent,
		HostMemUsed:     osRes.HostMemUsedBytes,
		HostMemTotal:    osRes.HostMemTotalBytes,
		HostStartedAt:   hostStarted,
		HostOS:          runtime.GOOS,
		HostPlatform:    plat,
		DockerCPU:       osRes.ContainerCPUPercent,
		DockerCPUCores:  osRes.ContainerCPUCores,
		DockerCPUUsed:   contUsedCores,
		DockerCPUQuota:  osRes.ContainerCPUQuota,
		DockerHostCPU:   dockerHostCPU,
		DockerMem:       osRes.ContainerMemPercent,
		DockerMemUsed:   osRes.ContainerMemUsed,
		DockerMemTotal:  osRes.ContainerMemTotal,
		DockerMemLimit:  osRes.ContainerMemLimit,
		DockerHostMem:   dockerHostMem,
		DiskPercent:     osRes.DiskPercent,
		DiskUsedBytes:   osRes.DiskUsedBytes,
		DiskTotalBytes:  osRes.DiskTotalBytes,
		Platform:        plat,
		StartedAt:       started.Format(time.RFC3339),
		UptimeSeconds:   uptimeSec,
		GoVersion:       runtime.Version(),
		Goroutines:      runtime.NumGoroutine(),
		GoMaxProcs:      runtime.GOMAXPROCS(0),
		HeapAllocBytes:  ms.HeapAlloc,
		HeapSysBytes:    ms.HeapSys,
		GoMemLimitBytes: memLimit,
		NumGC:           ms.NumGC,
		DBOpenConns:     dbOpen,
		DBInUse:         dbInUse,
		DBIdle:          dbIdle,
		DBMaxOpen:       dbMaxOpen,
		LastHeartbeatAt: now.Format(time.RFC3339),
		HeartbeatUnixMs: now.UnixMilli(),
	}
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// PublishNodeHeartbeat writes this instance's live telemetry to Redis (preferred) or DB ext_settings.
func (s *Server) PublishNodeHeartbeat(ctx context.Context) ClusterNodeSnapshot {
	snap := s.collectNodeSnapshot()
	payload, err := json.Marshal(snap)
	if err != nil {
		return snap
	}
	if s.redisClient != nil {
		pipe := s.redisClient.Pipeline()
		pipe.HSet(ctx, clusterNodesRedisKey, snap.InstanceID, string(payload))
		pipe.Expire(ctx, clusterNodesRedisKey, 5*time.Minute)
		_, _ = pipe.Exec(ctx)
		return snap
	}
	if s.db != nil {
		_ = s.db.WithContext(ctx).Table("ext_settings").Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "name"}},
			DoUpdates: clause.AssignmentColumns([]string{"value"}),
		}).Create(&struct {
			Name  string `gorm:"column:name"`
			Value string `gorm:"column:value"`
		}{
			Name:  clusterNodeDBKeyPrefix + snap.InstanceID,
			Value: string(payload),
		}).Error
	}
	return snap
}

// RemoveNodeHeartbeat removes this instance's registration on graceful shutdown.
func (s *Server) RemoveNodeHeartbeat(ctx context.Context) {
	if s == nil || s.instanceID == "" {
		return
	}
	if s.redisClient != nil {
		_ = s.redisClient.HDel(ctx, clusterNodesRedisKey, s.instanceID).Err()
		return
	}
	if s.db != nil {
		_ = s.db.WithContext(ctx).Table("ext_settings").Where("name = ?", clusterNodeDBKeyPrefix+s.instanceID).Delete(&struct{}{}).Error
	}
}

// RunClusterHeartbeat periodically reports container health & resource telemetry across all service roles.
func (s *Server) RunClusterHeartbeat(ctx context.Context) {
	if s == nil {
		return
	}
	s.PublishNodeHeartbeat(ctx)
	ticker := time.NewTicker(clusterHeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			rmCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			s.RemoveNodeHeartbeat(rmCtx)
			cancel()
			return
		case <-ticker.C:
			s.PublishNodeHeartbeat(ctx)
		}
	}
}

// ListClusterNodes returns all active/stale role nodes sorted deterministically, plus fresh self telemetry.
func (s *Server) ListClusterNodes(ctx context.Context) (nodes []ClusterNodeSnapshot, self ClusterNodeSnapshot, discovery string) {
	self = s.collectNodeSnapshot()
	nowMs := self.HeartbeatUnixMs
	staleMs := clusterNodeStaleThreshold.Milliseconds()
	expireMs := clusterNodeTTLThreshold.Milliseconds()

	rawByID := make(map[string]string, 8)
	discovery = "local"

	if s.redisClient != nil {
		discovery = "redis"
		if payload, err := json.Marshal(self); err == nil {
			pipe := s.redisClient.Pipeline()
			pipe.HSet(ctx, clusterNodesRedisKey, self.InstanceID, string(payload))
			pipe.Expire(ctx, clusterNodesRedisKey, 5*time.Minute)
			_, _ = pipe.Exec(ctx)
		}
		if res, err := s.redisClient.HGetAll(ctx, clusterNodesRedisKey).Result(); err == nil {
			for k, v := range res {
				rawByID[k] = v
			}
		}
	} else if s.db != nil {
		var rows []struct {
			Name  string
			Value string
		}
		if err := s.db.WithContext(ctx).Table("ext_settings").
			Select("name, value").
			Where("name LIKE ?", clusterNodeDBKeyPrefix+"%").
			Find(&rows).Error; err == nil {
			discovery = "database"
			for _, r := range rows {
				id := strings.TrimPrefix(r.Name, clusterNodeDBKeyPrefix)
				rawByID[id] = r.Value
			}
		}
	}

	byID := make(map[string]ClusterNodeSnapshot, len(rawByID)+1)
	var expiredIDs []string
	for id, raw := range rawByID {
		var node ClusterNodeSnapshot
		if json.Unmarshal([]byte(raw), &node) != nil || node.InstanceID == "" {
			expiredIDs = append(expiredIDs, id)
			continue
		}
		if node.InstanceID == self.InstanceID {
			continue
		}
		age := nowMs - node.HeartbeatUnixMs
		if age > expireMs {
			expiredIDs = append(expiredIDs, id)
			continue
		}
		node.IsSelf = false
		if age > staleMs {
			node.Status = "stale"
		} else {
			node.Status = "online"
		}
		byID[node.InstanceID] = node
	}
	if len(expiredIDs) > 0 {
		s.cleanupExpiredNodes(ctx, expiredIDs)
	}

	byID[self.InstanceID] = self
	nodes = make([]ClusterNodeSnapshot, 0, len(byID))
	for _, n := range byID {
		nodes = append(nodes, n)
	}
	slices.SortFunc(nodes, func(a, b ClusterNodeSnapshot) int {
		if c := cmp.Compare(roleSortOrder(a.Role), roleSortOrder(b.Role)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.InstanceName, b.InstanceName); c != 0 {
			return c
		}
		return cmp.Compare(a.InstanceID, b.InstanceID)
	})
	return nodes, self, discovery
}

func (s *Server) cleanupExpiredNodes(ctx context.Context, ids []string) {
	if s.redisClient != nil {
		_ = s.redisClient.HDel(ctx, clusterNodesRedisKey, ids...).Err()
		return
	}
	if s.db != nil {
		keys := make([]string, len(ids))
		for i, id := range ids {
			keys[i] = clusterNodeDBKeyPrefix + id
		}
		_ = s.db.WithContext(ctx).Table("ext_settings").Where("name IN ?", keys).Delete(&struct{}{}).Error
	}
}

func roleSortOrder(role string) int {
	switch role {
	case "all":
		return 0
	case "gateway":
		return 1
	case "admin":
		return 2
	case "worker":
		return 3
	default:
		return 4
	}
}
