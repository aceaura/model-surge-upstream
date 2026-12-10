package config

import (
	"strings"
	"testing"
	"time"
)

func envOf(kv map[string]string) Getenv {
	return func(k string) string { return kv[k] }
}

func fullEnv() map[string]string {
	return map[string]string{
		"MSU_PG_DSN":    "postgres://u:p@localhost:5432/msu",
		"MSU_ADMIN_KEY": "admin-secret",
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := LoadFrom(envOf(fullEnv()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Listen != defaultListen {
		t.Errorf("Listen = %q, want %q", cfg.Listen, defaultListen)
	}
	if cfg.CacheTTL != defaultCacheTTL {
		t.Errorf("CacheTTL = %v, want %v", cfg.CacheTTL, defaultCacheTTL)
	}
	if cfg.QuotaTTL != defaultQuotaTTL {
		t.Errorf("QuotaTTL = %v, want %v", cfg.QuotaTTL, defaultQuotaTTL)
	}
	if cfg.RedisAddr != "" {
		t.Errorf("RedisAddr = %q, want empty", cfg.RedisAddr)
	}
}

func TestLoadMissingRequired(t *testing.T) {
	for _, key := range []string{"MSU_PG_DSN", "MSU_ADMIN_KEY"} {
		env := fullEnv()
		delete(env, key)
		_, err := LoadFrom(envOf(env))
		if err == nil {
			t.Fatalf("missing %s: expected error", key)
		}
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q should name %s", err, key)
		}
	}
}

func TestLoadMissingAllNamesEach(t *testing.T) {
	_, err := LoadFrom(envOf(nil))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, key := range []string{"MSU_PG_DSN", "MSU_ADMIN_KEY"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q should name %s", err, key)
		}
	}
}

func TestLoadBlankIsMissing(t *testing.T) {
	env := fullEnv()
	env["MSU_ADMIN_KEY"] = "   "
	if _, err := LoadFrom(envOf(env)); err == nil {
		t.Fatal("whitespace-only key should count as missing")
	}
}

func TestLoadOptionalOverrides(t *testing.T) {
	env := fullEnv()
	env["MSU_LISTEN"] = ":9000"
	env["MSU_REDIS_ADDR"] = "localhost:6379"
	env["MSU_CACHE_TTL"] = "30s"
	env["MSU_QUOTA_TTL"] = "2m"
	cfg, err := LoadFrom(envOf(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Listen != ":9000" || cfg.RedisAddr != "localhost:6379" {
		t.Errorf("unexpected cfg: %+v", cfg)
	}
	if cfg.CacheTTL != 30*time.Second || cfg.QuotaTTL != 2*time.Minute {
		t.Errorf("ttl = %v/%v", cfg.CacheTTL, cfg.QuotaTTL)
	}
}

func TestLoadInvalidDuration(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"MSU_CACHE_TTL", "nope"},
		{"MSU_QUOTA_TTL", "-1s"},
		{"MSU_QUOTA_TTL", "0"},
	} {
		env := fullEnv()
		env[tc.key] = tc.value
		_, err := LoadFrom(envOf(env))
		if err == nil {
			t.Errorf("%s=%q: expected error", tc.key, tc.value)
			continue
		}
		if !strings.Contains(err.Error(), tc.key) {
			t.Errorf("error %q should name %s", err, tc.key)
		}
	}
}

func TestLoadEgressDefaults(t *testing.T) {
	cfg, err := LoadFrom(envOf(fullEnv()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.EgressTestURL != defaultEgressTestURL || cfg.MihomoBin != defaultMihomoBin || cfg.EgressDir != defaultEgressDir {
		t.Errorf("unexpected egress paths: %+v", cfg)
	}
	if cfg.EgressControllerPort != 17889 || cfg.EgressPortMin != 17890 || cfg.EgressPortMax != 17999 {
		t.Errorf("unexpected egress ports: %+v", cfg)
	}
}

func TestLoadEgressOverrides(t *testing.T) {
	env := fullEnv()
	env["MSU_EGRESS_TEST_URL"] = " https://example.test/health "
	env["MSU_MIHOMO_BIN"] = " /opt/mihomo "
	env["MSU_EGRESS_DIR"] = " /srv/msu/egress "
	env["MSU_EGRESS_CONTROLLER_PORT"] = "19090"
	env["MSU_EGRESS_PORT_MIN"] = "19091"
	env["MSU_EGRESS_PORT_MAX"] = "19100"
	cfg, err := LoadFrom(envOf(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.EgressTestURL != "https://example.test/health" || cfg.MihomoBin != "/opt/mihomo" || cfg.EgressDir != "/srv/msu/egress" {
		t.Errorf("unexpected overrides: %+v", cfg)
	}
	if cfg.EgressControllerPort != 19090 || cfg.EgressPortMin != 19091 || cfg.EgressPortMax != 19100 {
		t.Errorf("unexpected port overrides: %+v", cfg)
	}
}

func TestLoadInvalidEgressPorts(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"MSU_EGRESS_CONTROLLER_PORT", "0"},
		{"MSU_EGRESS_CONTROLLER_PORT", "65536"},
		{"MSU_EGRESS_PORT_MIN", "nope"},
		{"MSU_EGRESS_PORT_MAX", "-1"},
	} {
		env := fullEnv()
		env[tc.key] = tc.value
		_, err := LoadFrom(envOf(env))
		if err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s=%q: error %v should name key", tc.key, tc.value, err)
		}
	}
}

func TestLoadEgressPortRange(t *testing.T) {
	env := fullEnv()
	env["MSU_EGRESS_PORT_MIN"] = "18000"
	env["MSU_EGRESS_PORT_MAX"] = "17999"
	_, err := LoadFrom(envOf(env))
	if err == nil || !strings.Contains(err.Error(), "MSU_EGRESS_PORT_MIN/MAX") {
		t.Fatalf("expected range error, got %v", err)
	}
}
