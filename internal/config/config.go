package config

import (
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddr            string
	DataDir               string
	PublicURL             string
	Env                   string // "production" | "development" | "test"
	LogLevel              string
	BootstrapToken        string
	AllowInsecureHTTP     bool
	TrustedProxyCIDRs     []*net.IPNet
	ThrottleBypassCIDRs   []*net.IPNet
	MaxFileSizeBytes      int64
	MaxStorageBytes       int64
	MinFreeDiskBytes      int64
	MaxDiskUsageRatio     float64
	StagingTTL            time.Duration
	DefaultExpiry         time.Duration
	BlobPurgeGrace        time.Duration
	MaxConcurrentUploads  int
	MaxConcurrentDownload int
	MaxConcurrentZips     int
	MaxConnPerIP          int
	GlobalUploadBPS       int64
	GlobalDownloadBPS     int64
	PerTransferBPS        int64
	RateLimitBurst        int

	// Test-only deterministic overrides (ignored unless Env == "test")
	TestFreeBytes int64
	TestFailpoint string
}

func Load() *Config {
	env := getEnv("SHAREFUN_ENV", "production")
	cfg := &Config{
		ListenAddr:            getEnv("SHAREFUN_LISTEN_ADDR", "127.0.0.1:18090"),
		DataDir:               getEnv("SHAREFUN_DATA_DIR", "./data"),
		PublicURL:             strings.TrimRight(getEnv("SHAREFUN_PUBLIC_URL", ""), "/"),
		Env:                   env,
		LogLevel:              strings.ToLower(getEnv("SHAREFUN_LOG_LEVEL", "info")),
		BootstrapToken:        strings.TrimSpace(os.Getenv("SHAREFUN_BOOTSTRAP_TOKEN")),
		AllowInsecureHTTP:     getEnvBool("SHAREFUN_ALLOW_INSECURE_HTTP", true), // allows Tailscale HTTP with UI advisory
		TrustedProxyCIDRs:     parseCIDRs(getEnv("SHAREFUN_TRUSTED_PROXIES", "127.0.0.1/8,::1/128,172.16.0.0/12")),
		ThrottleBypassCIDRs:   parseCIDRs(getEnv("SHAREFUN_THROTTLE_BYPASS_CIDRS", "100.64.0.0/10,192.168.0.0/16,10.0.0.0/8,127.0.0.0/8,::1/128")),
		MaxFileSizeBytes:      getEnvBytes("SHAREFUN_MAX_FILE_SIZE_BYTES", getEnvInt64("SHAREFUN_MAX_FILE_SIZE_GB", 200)*1024*1024*1024),
		MaxStorageBytes:       getEnvBytes("SHAREFUN_MAX_STORAGE_BYTES", 0), // 0 = bounded by disk safety floor
		MinFreeDiskBytes:      getEnvBytes("SHAREFUN_MIN_FREE_DISK_BYTES", getEnvInt64("SHAREFUN_MIN_FREE_DISK_GB", 2)*1024*1024*1024),
		MaxDiskUsageRatio:     getEnvFloat("SHAREFUN_MAX_DISK_RATIO", 0.92),
		StagingTTL:            time.Duration(getEnvInt64("SHAREFUN_STAGING_TTL_HOURS", 72)) * time.Hour,
		DefaultExpiry:         time.Duration(getEnvInt64("SHAREFUN_DEFAULT_EXPIRY_HOURS", 168)) * time.Hour,
		BlobPurgeGrace:        time.Duration(getEnvInt64("SHAREFUN_BLOB_PURGE_GRACE_SECONDS", 60)) * time.Second,
		MaxConcurrentUploads:  int(getEnvInt64("SHAREFUN_MAX_CONCURRENT_UPLOADS", 4)),
		MaxConcurrentDownload: int(getEnvInt64("SHAREFUN_MAX_CONCURRENT_DOWNLOADS", 50)),
		MaxConcurrentZips:     int(getEnvInt64("SHAREFUN_MAX_CONCURRENT_ZIPS", 4)),
		MaxConnPerIP:          int(getEnvInt64("SHAREFUN_MAX_CONN_PER_IP", 16)),
		GlobalUploadBPS:       getEnvInt64("SHAREFUN_GLOBAL_UPLOAD_MBPS", 0) * 1024 * 1024 / 8,
		GlobalDownloadBPS:     getEnvInt64("SHAREFUN_GLOBAL_DOWNLOAD_MBPS", 0) * 1024 * 1024 / 8,
		PerTransferBPS:        getEnvInt64("SHAREFUN_PER_TRANSFER_MBPS", 0) * 1024 * 1024 / 8,
		RateLimitBurst:        int(getEnvInt64("SHAREFUN_RATE_LIMIT_BURST", 60)),
		TestFreeBytes:         -1,
	}

	if env == "test" {
		if v := os.Getenv("SHAREFUN_TEST_FREE_BYTES"); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				cfg.TestFreeBytes = n
			}
		}
		cfg.TestFailpoint = strings.TrimSpace(os.Getenv("SHAREFUN_TEST_FAILPOINT"))
		if v := os.Getenv("SHAREFUN_STAGING_TTL_SECONDS"); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
				cfg.StagingTTL = time.Duration(n) * time.Second
			}
		}
		cfg.BlobPurgeGrace = 0
	}

	return cfg
}

func (c *Config) IsPublicHTTPS() bool {
	return strings.HasPrefix(strings.ToLower(c.PublicURL), "https://")
}

func (c *Config) IsTrustedProxy(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, n := range c.TrustedProxyCIDRs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func (c *Config) IsThrottleBypassed(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, n := range c.ThrottleBypassCIDRs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func getEnv(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func getEnvBool(k string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(k)))
	if v == "" {
		return def
	}
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func getEnvInt64(k string, def int64) int64 {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def
	}
	return n
}

func getEnvBytes(k string, def int64) int64 {
	return getEnvInt64(k, def)
}

func getEnvFloat(k string, def float64) float64 {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return def
	}
	return f
}

func parseCIDRs(raw string) []*net.IPNet {
	var out []*net.IPNet
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if !strings.Contains(p, "/") {
			if ip := net.ParseIP(p); ip != nil {
				if ip.To4() != nil {
					p += "/32"
				} else {
					p += "/128"
				}
			}
		}
		if _, ipnet, err := net.ParseCIDR(p); err == nil {
			out = append(out, ipnet)
		}
	}
	return out
}
