// Package config 从环境变量加载服务配置。必需项缺失时立即报错并指名，
// 避免服务带着半份配置启动后在首个请求上才暴露问题。
package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

type Config struct {
	PGDSN       string
	AdminKey    string
	CORSOrigins []string
	RedisAddr   string
	Listen      string
	LogFile     string
	CacheTTL    time.Duration
	QuotaTTL    time.Duration

	EgressTestURL string
}

const (
	defaultListen        = ":12344"
	defaultCacheTTL      = 5 * time.Minute
	defaultQuotaTTL      = 60 * time.Second
	defaultEgressTestURL = "https://www.gstatic.com/generate_204"
)

// Getenv 便于测试注入环境。
type Getenv func(string) string

func Load() (Config, error) { return LoadFrom(os.Getenv) }

func LoadFrom(getenv Getenv) (Config, error) {
	var missing []string
	required := func(key string) string {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			missing = append(missing, key)
		}
		return v
	}

	cfg := Config{
		PGDSN:         required("MSU_PG_DSN"),
		AdminKey:      required("MSU_ADMIN_KEY"),
		RedisAddr:     strings.TrimSpace(getenv("MSU_REDIS_ADDR")),
		LogFile:       strings.TrimSpace(getenv("MSU_LOG_FILE")),
		Listen:        defaultListen,
		CacheTTL:      defaultCacheTTL,
		QuotaTTL:      defaultQuotaTTL,
		EgressTestURL: defaultEgressTestURL,
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required config: %s", strings.Join(missing, ", "))
	}

	if v := strings.TrimSpace(getenv("MSU_LISTEN")); v != "" {
		cfg.Listen = v
	}
	var err error
	if cfg.CORSOrigins, err = parseCORSOrigins(getenv("MSU_CORS_ORIGINS")); err != nil {
		return Config{}, err
	}
	if cfg.CacheTTL, err = duration(getenv, "MSU_CACHE_TTL", defaultCacheTTL); err != nil {
		return Config{}, err
	}
	if cfg.QuotaTTL, err = duration(getenv, "MSU_QUOTA_TTL", defaultQuotaTTL); err != nil {
		return Config{}, err
	}
	if v := strings.TrimSpace(getenv("MSU_EGRESS_TEST_URL")); v != "" {
		cfg.EgressTestURL = v
	}
	return cfg, nil
}

func parseCORSOrigins(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var origins []string
	for _, part := range strings.Split(raw, ",") {
		origin := strings.TrimSpace(part)
		if origin == "" {
			continue
		}
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
			(parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.ForceQuery ||
			parsed.Fragment != "" || strings.Contains(origin, "#") || parsed.User != nil {
			return nil, fmt.Errorf("invalid MSU_CORS_ORIGINS: entries must be absolute http(s) origins without path, query, fragment, or user information")
		}
		origins = append(origins, origin)
	}
	return origins, nil
}

func duration(getenv Getenv, key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %v", key, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("invalid %s: must be positive", key)
	}
	return d, nil
}
