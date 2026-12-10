// Package config 从环境变量加载服务配置。必需项缺失时立即报错并指名，
// 避免服务带着半份配置启动后在首个请求上才暴露问题。
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	PGDSN     string
	AdminKey  string
	RedisAddr string
	Listen    string
	CacheTTL  time.Duration
	QuotaTTL  time.Duration

	EgressTestURL        string
	MihomoBin            string
	EgressDir            string
	EgressControllerPort int
	EgressPortMin        int
	EgressPortMax        int
}

const (
	defaultListen               = ":12344"
	defaultCacheTTL             = 5 * time.Minute
	defaultQuotaTTL             = 60 * time.Second
	defaultEgressTestURL        = "https://www.gstatic.com/generate_204"
	defaultMihomoBin            = "/usr/local/bin/mihomo"
	defaultEgressDir            = "/var/lib/msu/egress"
	defaultEgressControllerPort = 17889
	defaultEgressPortMin        = 17890
	defaultEgressPortMax        = 17999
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
		PGDSN:                required("MSU_PG_DSN"),
		AdminKey:             required("MSU_ADMIN_KEY"),
		RedisAddr:            strings.TrimSpace(getenv("MSU_REDIS_ADDR")),
		Listen:               defaultListen,
		CacheTTL:             defaultCacheTTL,
		QuotaTTL:             defaultQuotaTTL,
		EgressTestURL:        defaultEgressTestURL,
		MihomoBin:            defaultMihomoBin,
		EgressDir:            defaultEgressDir,
		EgressControllerPort: defaultEgressControllerPort,
		EgressPortMin:        defaultEgressPortMin,
		EgressPortMax:        defaultEgressPortMax,
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required config: %s", strings.Join(missing, ", "))
	}

	if v := strings.TrimSpace(getenv("MSU_LISTEN")); v != "" {
		cfg.Listen = v
	}
	var err error
	if cfg.CacheTTL, err = duration(getenv, "MSU_CACHE_TTL", defaultCacheTTL); err != nil {
		return Config{}, err
	}
	if cfg.QuotaTTL, err = duration(getenv, "MSU_QUOTA_TTL", defaultQuotaTTL); err != nil {
		return Config{}, err
	}
	for key, dst := range map[string]*string{
		"MSU_EGRESS_TEST_URL": &cfg.EgressTestURL,
		"MSU_MIHOMO_BIN":      &cfg.MihomoBin,
		"MSU_EGRESS_DIR":      &cfg.EgressDir,
	} {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			*dst = v
		}
	}
	if cfg.EgressControllerPort, err = port(getenv, "MSU_EGRESS_CONTROLLER_PORT", defaultEgressControllerPort); err != nil {
		return Config{}, err
	}
	if cfg.EgressPortMin, err = port(getenv, "MSU_EGRESS_PORT_MIN", defaultEgressPortMin); err != nil {
		return Config{}, err
	}
	if cfg.EgressPortMax, err = port(getenv, "MSU_EGRESS_PORT_MAX", defaultEgressPortMax); err != nil {
		return Config{}, err
	}
	if cfg.EgressPortMin > cfg.EgressPortMax {
		return Config{}, fmt.Errorf("invalid MSU_EGRESS_PORT_MIN/MAX: min must not exceed max")
	}
	return cfg, nil
}

func port(getenv Getenv, key string, fallback int) (int, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}
	p, err := strconv.Atoi(raw)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("invalid %s: must be an integer between 1 and 65535", key)
	}
	return p, nil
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
