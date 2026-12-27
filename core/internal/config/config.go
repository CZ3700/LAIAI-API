// Package config：env-only 配置加载（设计 §4 移植旧平台 MustLoad 模式）。
// 红线（禁止移植黑名单 #8 的反向）：关键密钥缺失 = 拒绝启动，绝不静默生成随机值。
package config

import (
	"cmp"
	"fmt"
	"log/slog"
	"net"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/crypto"
)

type Config struct {
	DSN                      string               // LAIAI_DSN，必填
	ListenAddr               string               // LAIAI_LISTEN_ADDR，默认 :8080
	AuthSecret               []byte               // LAIAI_AUTH_SECRET，必填且 >= 32 字符（session token HMAC）
	AdminToken               []byte               // LAIAI_ADMIN_TOKEN，可选；设置则须 >= 32 字符，未设置 admin API 整组禁用
	Keyring                  *crypto.Keyring      // LAIAI_DATA_KEYS + LAIAI_DATA_KEY_ACTIVE，可选；未设置则渠道管理/relay 禁用
	RedisAddr                string               // LAIAI_REDIS_ADDR，可选（跨实例限流需要；空=退化进程内限流）
	RedisPassword            string               // LAIAI_REDIS_PASSWORD，可选（compose 的 redis 启用 requirepass）
	ReplicaDSNs              []string             // LAIAI_DSN_REPLICAS
	DBMaxOpenConns           int                  // LAIAI_DB_MAX_OPEN_CONNS，按角色默认 128(gateway/all) 或 32(admin/worker)
	DBMaxIdleConns           int                  // LAIAI_DB_MAX_IDLE_CONNS，按角色默认 64(gateway/all) 或 16(admin/worker)
	DBCompletionReserve      bool                 // LAIAI_DB_COMPLETION_RESERVE, one primary pool slot for completion writes.
	Role                     string               // LAIAI_ROLE: all | gateway | admin | worker
	StreamMaxDuration        time.Duration        // LAIAI_STREAM_MAX_DURATION，默认 600s
	UpstreamFirstByteTimeout time.Duration        // LAIAI_UPSTREAM_FIRST_BYTE_TIMEOUT，默认 120s
	StreamChunkIdleTimeout   time.Duration        // LAIAI_STREAM_CHUNK_IDLE_TIMEOUT，默认 120s
	AdaptiveMode             string               // LAIAI_ADAPTIVE_MODE
	Telemetry                string               // LAIAI_RELAY_TELEMETRY
	Rates                    admission.RatePolicy // LAIAI_RATE_POLICY_JSON
	Capacity                 admission.Policy     // LAIAI_ADMISSION_JSON
	MaxInflightRequests      int                  // LAIAI_MAX_INFLIGHT_REQUESTS，0=不限
	DispatchLimit            int                  // LAIAI_RELAY_MAX_DISPATCHES (1..3)
	ChannelMaxConcurrent     int                  // LAIAI_CHANNEL_MAX_CONCURRENT，0=不限
	ShutdownGrace            time.Duration        // LAIAI_SHUTDOWN_GRACE，0=默认 45s
	GoMemLimit               int64                // LAIAI_GOMEMLIMIT（字节；支持 auto / 12GiB / 4096MiB），0=不设
	GoGC                     int                  // LAIAI_GOGC，设 GoMemLimit 时默认 200
	InvocationRetentionDays  int
	TrustedProxies           []string
	SMTPHost                 string // LAIAI_SMTP_HOST
	SMTPPort                 int    // LAIAI_SMTP_PORT，默认 587
	SMTPUsername             string // LAIAI_SMTP_USERNAME
	SMTPPassword             string // LAIAI_SMTP_PASSWORD
	SMTPFrom                 string // LAIAI_SMTP_FROM，默认取 username
}

// Load 读取并校验配置；任何关键项非法返回 error（调用方应直接退出）。
func Load() (*Config, error) {
	c := &Config{
		DSN:           os.Getenv("LAIAI_DSN"),
		ListenAddr:    getenvDefault("LAIAI_LISTEN_ADDR", ":8080"),
		RedisAddr:     os.Getenv("LAIAI_REDIS_ADDR"),
		RedisPassword: os.Getenv("LAIAI_REDIS_PASSWORD"),
	}
	if c.DSN == "" {
		return nil, fmt.Errorf("config: LAIAI_DSN is required")
	}
	for _, dsn := range strings.Split(os.Getenv("LAIAI_DSN_REPLICAS"), ",") {
		if s := strings.TrimSpace(dsn); s != "" {
			c.ReplicaDSNs = append(c.ReplicaDSNs, s)
		}
	}
	role, err := parseServiceRole(os.Getenv("LAIAI_ROLE"))
	if err != nil {
		return nil, err
	}
	c.Role = role

	defaultOpen, defaultIdle := 128, 64
	if !c.ServesGateway() {
		defaultOpen, defaultIdle = 32, 16
	}
	var perr error
	if c.DBMaxOpenConns, perr = getenvInt("LAIAI_DB_MAX_OPEN_CONNS", defaultOpen, 1); perr != nil {
		return nil, perr
	}
	if c.DBMaxIdleConns, perr = getenvInt("LAIAI_DB_MAX_IDLE_CONNS", defaultIdle, 0); perr != nil {
		return nil, perr
	}
	c.DBMaxIdleConns = min(c.DBMaxIdleConns, c.DBMaxOpenConns)
	switch os.Getenv("LAIAI_DB_COMPLETION_RESERVE") {
	case "", "0":
	case "1":
		c.DBCompletionReserve = c.ServesGateway()
		if c.DBCompletionReserve && c.DBMaxOpenConns < 4 {
			return nil, fmt.Errorf("LAIAI_DB_COMPLETION_RESERVE requires LAIAI_DB_MAX_OPEN_CONNS >= 4")
		}
	default:
		return nil, fmt.Errorf("LAIAI_DB_COMPLETION_RESERVE must be 0 or 1")
	}

	if c.StreamMaxDuration, perr = getenvDuration("LAIAI_STREAM_MAX_DURATION", 600*time.Second, time.Second); perr != nil {
		return nil, perr
	}
	if c.UpstreamFirstByteTimeout, perr = getenvDuration("LAIAI_UPSTREAM_FIRST_BYTE_TIMEOUT", 120*time.Second, time.Second); perr != nil {
		return nil, perr
	}
	if c.StreamChunkIdleTimeout, perr = getenvDuration("LAIAI_STREAM_CHUNK_IDLE_TIMEOUT", 120*time.Second, time.Second); perr != nil {
		return nil, perr
	}
	c.AdaptiveMode = getenvDefault("LAIAI_ADAPTIVE_MODE", "shadow")
	switch c.AdaptiveMode {
	case "off", "shadow", "active":
	default:
		return nil, fmt.Errorf("LAIAI_ADAPTIVE_MODE must be off, shadow or active")
	}
	c.Telemetry = getenvDefault("LAIAI_RELAY_TELEMETRY", "full")
	switch c.Telemetry {
	case "full", "private", "counters":
	default:
		return nil, fmt.Errorf("LAIAI_RELAY_TELEMETRY must be full, private or counters")
	}
	if c.Rates, perr = admission.ParseRates(os.Getenv("LAIAI_RATE_POLICY_JSON"), c.RedisAddr != ""); perr != nil {
		return nil, fmt.Errorf("LAIAI_RATE_POLICY_JSON: %w", perr)
	}
	if c.Capacity, perr = admission.Parse(os.Getenv("LAIAI_ADMISSION_JSON"), c.RedisAddr != ""); perr != nil {
		return nil, fmt.Errorf("LAIAI_ADMISSION_JSON: %w", perr)
	}
	if c.MaxInflightRequests, perr = getenvInt("LAIAI_MAX_INFLIGHT_REQUESTS", 0, 0); perr != nil {
		return nil, perr
	}
	if c.DispatchLimit, perr = getenvInt("LAIAI_RELAY_MAX_DISPATCHES", 3, 1); perr != nil {
		return nil, perr
	}
	if c.DispatchLimit > 3 {
		return nil, fmt.Errorf("LAIAI_RELAY_MAX_DISPATCHES must be between 1 and 3")
	}
	if c.ChannelMaxConcurrent, perr = getenvInt("LAIAI_CHANNEL_MAX_CONCURRENT", 0, 0); perr != nil {
		return nil, perr
	}
	if c.ShutdownGrace, perr = getenvDuration("LAIAI_SHUTDOWN_GRACE", 0, 0); perr != nil {
		return nil, perr
	}
	if c.ShutdownGrace > 0 && c.ShutdownGrace < 20*time.Second {
		return nil, fmt.Errorf("config: LAIAI_SHUTDOWN_GRACE must be 0 or >= 20s")
	}
	if c.GoMemLimit, perr = parseGoMemLimit(os.Getenv("LAIAI_GOMEMLIMIT")); perr != nil {
		return nil, perr
	}
	if rawGOGC := strings.TrimSpace(os.Getenv("LAIAI_GOGC")); rawGOGC != "" {
		n, err := strconv.Atoi(rawGOGC)
		if err != nil || n < 10 {
			return nil, fmt.Errorf("config: LAIAI_GOGC must be an integer >= 10")
		}
		c.GoGC = n
	} else if c.GoMemLimit > 0 && strings.TrimSpace(os.Getenv("GOGC")) == "" {
		c.GoGC = 200
	}
	secret := os.Getenv("LAIAI_AUTH_SECRET")
	if len(secret) < 32 {
		return nil, fmt.Errorf("config: LAIAI_AUTH_SECRET is required and must be >= 32 chars (refusing to auto-generate: tokens must survive restarts)")
	}
	c.AuthSecret = []byte(secret)

	if admin := os.Getenv("LAIAI_ADMIN_TOKEN"); admin != "" {
		if len(admin) < 32 {
			return nil, fmt.Errorf("config: LAIAI_ADMIN_TOKEN must be >= 32 chars when set")
		}
		c.AdminToken = []byte(admin)
	}

	c.InvocationRetentionDays = 30
	if v := os.Getenv("LAIAI_INVOCATION_RETENTION_DAYS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("config: LAIAI_INVOCATION_RETENTION_DAYS must be a non-negative integer")
		}
		c.InvocationRetentionDays = n
	}

	for _, p := range strings.Split(os.Getenv("LAIAI_TRUSTED_PROXIES"), ",") {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		if s != "none" {
			if _, _, err := net.ParseCIDR(s); err != nil && net.ParseIP(s) == nil {
				return nil, fmt.Errorf("config: LAIAI_TRUSTED_PROXIES entry %q is not a valid IP or CIDR", s)
			}
		}
		c.TrustedProxies = append(c.TrustedProxies, s)
	}
	if len(c.TrustedProxies) > 1 {
		for _, p := range c.TrustedProxies {
			if p == "none" {
				return nil, fmt.Errorf("config: LAIAI_TRUSTED_PROXIES value \"none\" must be used alone, not mixed with CIDR entries")
			}
		}
	}

	if spec := os.Getenv("LAIAI_DATA_KEYS"); spec != "" {
		active := os.Getenv("LAIAI_DATA_KEY_ACTIVE")
		if active == "" {
			return nil, fmt.Errorf("config: LAIAI_DATA_KEY_ACTIVE is required when LAIAI_DATA_KEYS is set")
		}
		kr, err := crypto.NewKeyring(spec, active)
		if err != nil {
			return nil, fmt.Errorf("config: %w", err)
		}
		c.Keyring = kr
	}

	c.SMTPHost = os.Getenv("LAIAI_SMTP_HOST")
	c.SMTPPort = 587
	if v := os.Getenv("LAIAI_SMTP_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.SMTPPort = n
		}
	}
	c.SMTPUsername = os.Getenv("LAIAI_SMTP_USERNAME")
	c.SMTPPassword = os.Getenv("LAIAI_SMTP_PASSWORD")
	c.SMTPFrom = os.Getenv("LAIAI_SMTP_FROM")
	return c, nil
}

func (c *Config) ServesGateway() bool {
	r := cmp.Or(c.Role, "all")
	return r == "all" || r == "gateway"
}

func (c *Config) ServesAdmin() bool {
	r := cmp.Or(c.Role, "all")
	return r == "all" || r == "admin"
}

func (c *Config) RunsWorker() bool {
	r := cmp.Or(c.Role, "all")
	return r == "all" || r == "worker"
}

// ApplyRuntimeTuning configures GOMEMLIMIT and GOGC soft/hard runtime balance at startup.
func (c *Config) ApplyRuntimeTuning(log *slog.Logger) {
	if c == nil {
		return
	}
	if c.GoMemLimit > 0 {
		prev := debug.SetMemoryLimit(c.GoMemLimit)
		if log != nil {
			log.Info("runtime memory limit configured", "gomemlimit_bytes", c.GoMemLimit, "prev_bytes", prev)
		}
	}
	if c.GoGC > 0 {
		prev := debug.SetGCPercent(c.GoGC)
		if log != nil {
			log.Info("runtime gogc configured", "gogc", c.GoGC, "prev", prev)
		}
	}
}

func parseServiceRole(raw string) (string, error) {
	role := strings.ToLower(strings.TrimSpace(raw))
	if role == "" {
		return "all", nil
	}
	switch role {
	case "all", "gateway", "admin", "worker":
		return role, nil
	default:
		return "", fmt.Errorf("config: LAIAI_ROLE must be one of all, gateway, admin, worker")
	}
}

func getenvDuration(key string, def, minVal time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		if secs, serr := strconv.ParseInt(v, 10, 64); serr == nil {
			d = time.Duration(secs) * time.Second
			err = nil
		}
	}
	if err != nil || d < minVal {
		return 0, fmt.Errorf("config: %s must be a valid duration >= %s", key, minVal)
	}
	return d, nil
}

func parseGoMemLimit(raw string) (int64, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0, nil
	}
	if strings.EqualFold(v, "auto") {
		return detectCgroupMemoryLimit80Pct(), nil
	}
	n, err := parseByteSize(v)
	if err != nil || n < 64<<20 {
		return 0, fmt.Errorf("config: LAIAI_GOMEMLIMIT must be >= 64MiB or \"auto\"")
	}
	return n, nil
}

func parseByteSize(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	upper := strings.ToUpper(s)
	type suffix struct {
		unit string
		mult int64
	}
	suffixes := []suffix{
		{"GIB", 1 << 30},
		{"MIB", 1 << 20},
		{"KIB", 1 << 10},
		{"GB", 1_000_000_000},
		{"MB", 1_000_000},
		{"KB", 1_000},
		{"B", 1},
	}
	for _, item := range suffixes {
		if numStr, ok := strings.CutSuffix(upper, item.unit); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(numStr), 10, 64)
			if err != nil || n <= 0 || n > (1<<62)/item.mult {
				return 0, fmt.Errorf("invalid byte size %q", raw)
			}
			return n * item.mult, nil
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid byte size %q", raw)
	}
	return n, nil
}

func detectCgroupMemoryLimit80Pct() int64 {
	for _, path := range []string{
		"/sys/fs/cgroup/memory.max",
		"/sys/fs/cgroup/memory/memory.limit_in_bytes",
	} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		txt := strings.TrimSpace(string(data))
		if txt == "" || strings.EqualFold(txt, "max") {
			continue
		}
		limit, err := strconv.ParseInt(txt, 10, 64)
		if err != nil || limit < 128<<20 || limit >= (1<<50) {
			continue
		}
		return limit * 80 / 100
	}
	return 0
}

func getenvDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// getenvInt 解析整数 env（连接池旋钮）。区分「未设置」与「设了非法值」：未设置用 def；设了就必须是
// ≥min 的合法整数，否则 fail-loud 报错而非静默回退——与 RETENTION_DAYS 等必填项纪律一致，不让运维
// 误以为生效的配置被悄悄吞掉。min 让调用方区分「允许 0」(idle) 与「必须 ≥1」(open，0=无上限有害)。
func getenvInt(key string, def, min int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min {
		return 0, fmt.Errorf("config: %s must be an integer >= %d", key, min)
	}
	return n, nil
}
