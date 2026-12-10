package egress

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/aceaura/model-surge-upstream/backend/ringlog"
)

func TestMain(m *testing.M) {
	if os.Getenv("TEST_FAKE_MIHOMO") == "1" {
		os.Exit(fakeMihomoMain(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func TestCoreOutputNeverLogsSensitiveNetworkDetails(t *testing.T) {
	ringlog.Clear()
	t.Cleanup(ringlog.Clear)
	supervisor := &coreSupervisor{}
	supervisor.scanOutput(strings.NewReader("time=now level=warning msg=\"[TCP] dial 43.159.246.12:4007 https://user:node-pass@sub.example.com/feed?token=feed-secret controller-secret\"\n"))

	waitFor(t, func() bool { return len(ringlog.Since(0)) == 1 })
	entries := ringlog.Since(0)
	if entries[0].Source != "mihomo" || entries[0].Level != ringlog.LevelWarn {
		t.Fatalf("entry = %+v", entries[0])
	}
	for _, sensitive := range []string{"43.159.246.12", "4007", "node-pass", "feed-secret", "controller-secret", "sub.example.com", "[TCP]"} {
		if strings.Contains(entries[0].Msg, sensitive) {
			t.Fatalf("core log leaked %q: %q", sensitive, entries[0].Msg)
		}
	}
}

func TestCoreReadyDisableAndPrivateFiles(t *testing.T) {
	core, _, port := newFakeCore(t)
	desired := fakeDesired(port, "node", "https://provider.test/feed")
	applyCore(t, core, desired, false)
	waitFor(t, func() bool { return core.Status().State == CoreReady })
	status := core.Status()
	if status.Version != "fake-1.19.34" || status.StartedAt == nil {
		t.Fatalf("status = %+v", status)
	}
	if err := core.NodeState("sub_a", "node"); err != nil {
		t.Fatalf("NodeState: %v", err)
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		t.Fatalf("listener not ready: %v", err)
	}
	_ = conn.Close()

	active, err := os.ReadFile(filepath.Join(core.cfg.Dir, "active.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc renderDocument
	if err := yaml.Unmarshal(active, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Secret) != 64 || doc.Secret == "caller-secret" {
		t.Errorf("secret should be fresh 32-byte hex, got length %d", len(doc.Secret))
	}
	if doc.ExternalController != "127.0.0.1:"+strconv.Itoa(core.cfg.ControllerPort) {
		t.Errorf("controller = %q", doc.ExternalController)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{
			core.cfg.Dir: 0o700, filepath.Join(core.cfg.Dir, "providers"): 0o700,
			filepath.Join(core.cfg.Dir, "active.yaml"): 0o600,
		} {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != want {
				t.Errorf("%s mode = %o, want %o", path, got, want)
			}
		}
	}

	applyCore(t, core, Desired{}, false)
	if got := core.Status().State; got != CoreDisabled {
		t.Fatalf("state after last subscription = %s", got)
	}
	if conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatal("listener remained open after disable")
	}
}

func TestCoreCandidateValidationFailureDoesNotReload(t *testing.T) {
	core, logPath, port := newFakeCore(t)
	initial := fakeDesired(port, "node", "https://provider.test/feed")
	applyCore(t, core, initial, false)
	waitFor(t, func() bool { return core.Status().State == CoreReady })
	activePath := filepath.Join(core.cfg.Dir, "active.yaml")
	before, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	reloadsBefore := countFakeLog(logPath, "reload")

	invalid := fakeDesired(port, "node2", "https://provider.test/test-fail")
	applyCore(t, core, invalid, true)
	after, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("failed candidate replaced active config")
	}
	if got := countFakeLog(logPath, "reload"); got != reloadsBefore {
		t.Fatalf("reload count = %d, want %d", got, reloadsBefore)
	}
	if status := core.Status(); status.State != CoreReady || status.LastError == "" {
		t.Errorf("status after rejected candidate = %+v", status)
	}
	if err := core.NodeState("sub_a", "node"); err != nil {
		t.Errorf("previous snapshot was not retained: %v", err)
	}
}

func TestCoreReloadFailureRollsBackActiveConfig(t *testing.T) {
	core, logPath, port := newFakeCore(t)
	initial := fakeDesired(port, "node", "https://provider.test/feed")
	applyCore(t, core, initial, false)
	waitFor(t, func() bool { return core.Status().State == CoreReady })
	activePath := filepath.Join(core.cfg.Dir, "active.yaml")
	before, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}

	changed := fakeDesired(port, "node2", "https://provider.test/reload-fail")
	applyCore(t, core, changed, true)
	after, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("reload failure changed active config")
	}
	entries := fakeLogEntries(logPath)
	var reloads []string
	for _, entry := range entries {
		if strings.HasPrefix(entry, "reload ") {
			reloads = append(reloads, entry)
		}
	}
	if len(reloads) != 2 || !strings.Contains(reloads[0], "candidate.yaml") || !strings.Contains(reloads[1], "active.yaml") {
		t.Fatalf("reload/rollback sequence = %v", reloads)
	}
	if status := core.Status(); status.State != CoreReady || status.LastError == "" {
		t.Errorf("rollback status = %+v", status)
	}
	if err := core.NodeState("sub_a", "node"); err != nil {
		t.Errorf("old node unavailable after rollback: %v", err)
	}
}

func TestCoreReadinessTimeoutRollsBackAfterApplyContextCancel(t *testing.T) {
	core, logPath, oldPort := newFakeCore(t)
	initial := fakeDesired(oldPort, "node", "https://provider.test/feed")
	applyCore(t, core, initial, false)
	waitFor(t, func() bool { return core.Status().State == CoreReady })
	activePath := filepath.Join(core.cfg.Dir, "active.yaml")
	before, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}

	changed := fakeDesired(reservePort(t), "node2", "https://provider.test/ready-fail")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	err = core.Apply(ctx, changed)
	cancel()
	if err == nil {
		t.Fatal("Apply unexpectedly succeeded")
	}
	waitFor(t, func() bool { return countFakeLog(logPath, "reload ") >= 2 })
	waitFor(t, func() bool { return core.Status().State == CoreReady })
	after, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("readiness failure changed active config")
	}
	entries := fakeLogEntries(logPath)
	var reloads []string
	for _, entry := range entries {
		if strings.HasPrefix(entry, "reload ") {
			reloads = append(reloads, entry)
		}
	}
	if len(reloads) != 2 || !strings.Contains(reloads[1], "active.yaml") {
		t.Fatalf("rollback did not reload active config: %v", reloads)
	}
}

func TestCoreCrashBackoffRegeneratesSecret(t *testing.T) {
	core, logPath, port := newFakeCore(t)
	t.Setenv("FAKE_MIHOMO_CRASH_AFTER", "80ms")
	core.backoffInitial = 20 * time.Millisecond
	core.backoffMax = 40 * time.Millisecond
	applyCore(t, core, fakeDesired(port, "node", "https://provider.test/feed"), false)
	waitFor(t, func() bool { return countFakeLog(logPath, "start ") >= 2 })
	entries := fakeLogEntries(logPath)
	secrets := make(map[string]struct{})
	for _, entry := range entries {
		if fields := strings.Fields(entry); len(fields) == 2 && fields[0] == "start" {
			if len(fields[1]) != 64 {
				t.Errorf("secret length = %d", len(fields[1]))
			}
			secrets[fields[1]] = struct{}{}
		}
	}
	if len(secrets) < 2 {
		t.Fatalf("process restarts reused secret: %v", entries)
	}
	core.Stop()
	stopped := countFakeLog(logPath, "start ")
	time.Sleep(150 * time.Millisecond)
	if got := countFakeLog(logPath, "start "); got != stopped {
		t.Fatalf("process restarted after Stop: %d -> %d", stopped, got)
	}
}

func TestCoreStopReapsProcess(t *testing.T) {
	core, _, port := newFakeCore(t)
	applyCore(t, core, fakeDesired(port, "node", "https://provider.test/feed"), false)
	waitFor(t, func() bool { return core.Status().State == CoreReady })
	core.Stop()
	if got := core.Status().State; got != CoreDisabled {
		t.Errorf("state after Stop = %s", got)
	}
	if conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatal("fake mihomo survived Stop")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := core.Apply(ctx, Desired{}); err == nil {
		t.Fatal("Apply after Stop should fail")
	}
}

func TestCoreMissingExecutableSetsError(t *testing.T) {
	core, _, port := newFakeCore(t)
	core.cfg.Bin = filepath.Join(t.TempDir(), "missing-mihomo")
	applyCore(t, core, fakeDesired(port, "node", "https://provider.test/feed"), true)
	if status := core.Status(); status.State != CoreError || status.LastError == "" {
		t.Fatalf("status = %+v", status)
	}
}

func newFakeCore(t *testing.T) (*Core, string, int) {
	t.Helper()
	controllerPort := reservePort(t)
	listenerPort := reservePort(t)
	logPath := filepath.Join(t.TempDir(), "fake-mihomo.log")
	t.Setenv("TEST_FAKE_MIHOMO", "1")
	t.Setenv("FAKE_MIHOMO_LOG", logPath)
	core := NewCore(CoreConfig{
		Bin: os.Args[0], Dir: t.TempDir(), ControllerPort: controllerPort,
		PortMin: listenerPort, PortMax: listenerPort,
	})
	core.startupTimeout = 2 * time.Second
	core.stopTimeout = 300 * time.Millisecond
	core.pollInterval = 10 * time.Millisecond
	core.backoffInitial = 30 * time.Millisecond
	core.backoffMax = 120 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	go core.Run(ctx)
	waitFor(t, func() bool {
		core.mu.RLock()
		defer core.mu.RUnlock()
		return core.started
	})
	t.Cleanup(func() {
		core.Stop()
		cancel()
	})
	return core, logPath, listenerPort
}

func fakeDesired(port int, node, subscriptionURL string) Desired {
	return Desired{
		Secret: "caller-secret",
		Subscriptions: []Subscription{{
			ID: "sub_a", URL: subscriptionURL, AutoUpdate: true, IntervalMinutes: 30,
		}},
		Profiles: []Profile{{
			ID: "px_a", Kind: KindSubscription, SubscriptionID: "sub_a", NodeName: node, ListenPort: port,
		}},
	}
}

func applyCore(t *testing.T, core *Core, desired Desired, wantError bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	err := core.Apply(ctx, desired)
	if wantError && err == nil {
		t.Fatal("Apply unexpectedly succeeded")
	}
	if !wantError && err != nil {
		t.Fatalf("Apply: %v", err)
	}
}

func reservePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func fakeLogEntries(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func countFakeLog(path, prefix string) int {
	count := 0
	for _, entry := range fakeLogEntries(path) {
		if strings.HasPrefix(entry, prefix) {
			count++
		}
	}
	return count
}

type fakeMihomoConfig struct {
	Secret             string `yaml:"secret"`
	ExternalController string `yaml:"external-controller"`
	ProxyProviders     map[string]struct {
		Type string `yaml:"type"`
	} `yaml:"proxy-providers"`
	ProxyGroups []struct {
		Name            string   `yaml:"name"`
		Use             []string `yaml:"use"`
		DefaultSelected string   `yaml:"default-selected"`
	} `yaml:"proxy-groups"`
	Listeners []struct {
		Name string `yaml:"name"`
		Port int    `yaml:"port"`
	} `yaml:"listeners"`
}

type fakeMihomo struct {
	mu        sync.RWMutex
	config    fakeMihomoConfig
	listeners map[int]net.Listener
	server    *http.Server
}

func fakeMihomoMain(args []string) int {
	configPath := fakeConfigPath(args)
	data, err := os.ReadFile(configPath)
	if err != nil {
		return 2
	}
	if contains(args, "-t") {
		fakeAppendLog("validate " + filepath.Base(configPath))
		if bytes.Contains(data, []byte("test-fail")) {
			return 2
		}
		return 0
	}
	var cfg fakeMihomoConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return 2
	}
	fakeAppendLog("start " + cfg.Secret)
	fake := fakeMihomoConfigServer(cfg)
	code := fake.run()
	fakeAppendLog("exit")
	return code
}

func fakeMihomoConfigServer(cfg fakeMihomoConfig) *fakeMihomo {
	fake := &fakeMihomo{config: cfg, listeners: map[int]net.Listener{}}
	controller, err := net.Listen("tcp", cfg.ExternalController)
	if err != nil {
		fakeAppendLog("controller-error")
		return fake
	}
	fake.listeners[-1] = controller
	mux := http.NewServeMux()
	mux.HandleFunc("/version", fake.version)
	mux.HandleFunc("/configs", fake.reload)
	mux.HandleFunc("/providers/proxies", fake.providers)
	mux.HandleFunc("/proxies/", fake.proxy)
	fake.server = &http.Server{Handler: mux}
	return fake
}

func (f *fakeMihomo) run() int {
	if f.server == nil {
		return 2
	}
	if err := f.openListeners(f.config); err != nil {
		fakeAppendLog("listener-error")
		return 2
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- f.server.Serve(f.listeners[-1]) }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	var crash <-chan time.Time
	if raw := os.Getenv("FAKE_MIHOMO_CRASH_AFTER"); raw != "" {
		if delay, err := time.ParseDuration(raw); err == nil {
			crash = time.After(delay)
		}
	}
	select {
	case <-signals:
		_ = f.server.Close()
		f.closeListeners()
		return 0
	case <-crash:
		return 3
	case <-serveErr:
		return 1
	}
}

func (f *fakeMihomo) version(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"version": "fake-1.19.34"})
}

func (f *fakeMihomo) reload(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	var body struct{ Path string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	fakeAppendLog("reload " + filepath.Base(body.Path))
	data, err := os.ReadFile(body.Path)
	if err != nil || bytes.Contains(data, []byte("reload-fail")) {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var cfg fakeMihomoConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	readyFail := bytes.Contains(data, []byte("ready-fail"))
	if !readyFail {
		if err := f.openListeners(cfg); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
	f.mu.Lock()
	f.config = cfg
	f.mu.Unlock()
	f.closeRemovedListeners(cfg)
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeMihomo) providers(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	f.mu.RLock()
	cfg := f.config
	f.mu.RUnlock()
	providers := map[string]any{}
	for name := range cfg.ProxyProviders {
		providers[name] = map[string]any{"type": "http", "updatedAt": time.Now().UTC().Format(time.RFC3339), "proxies": []any{}}
	}
	for _, group := range cfg.ProxyGroups {
		if len(group.Use) == 0 {
			continue
		}
		name := group.DefaultSelected
		provider := providers[group.Use[0]].(map[string]any)
		provider["proxies"] = append(provider["proxies"].([]any), map[string]any{
			"name": name, "type": "Shadowsocks", "history": []any{map[string]int{"delay": 10}},
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"providers": providers})
}

func (f *fakeMihomo) proxy(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/proxies/")
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.config.ProxyGroups {
		group := &f.config.ProxyGroups[i]
		if group.Name != name {
			continue
		}
		if r.Method == http.MethodPut {
			var body struct {
				Name string `json:"name"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			group.DefaultSelected = body.Name
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"name": name, "type": "Selector", "now": group.DefaultSelected})
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (f *fakeMihomo) authorized(w http.ResponseWriter, r *http.Request) bool {
	f.mu.RLock()
	secret := f.config.Secret
	f.mu.RUnlock()
	if r.Header.Get("Authorization") != "Bearer "+secret {
		w.WriteHeader(http.StatusUnauthorized)
		return false
	}
	return true
}

func (f *fakeMihomo) openListeners(cfg fakeMihomoConfig) error {
	for _, listener := range cfg.Listeners {
		if f.listeners[listener.Port] != nil {
			continue
		}
		bound, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(listener.Port)))
		if err != nil {
			return err
		}
		f.listeners[listener.Port] = bound
	}
	return nil
}

func (f *fakeMihomo) closeRemovedListeners(cfg fakeMihomoConfig) {
	keep := map[int]bool{-1: true}
	for _, listener := range cfg.Listeners {
		keep[listener.Port] = true
	}
	for port, listener := range f.listeners {
		if !keep[port] {
			_ = listener.Close()
			delete(f.listeners, port)
		}
	}
}

func (f *fakeMihomo) closeListeners() {
	for port, listener := range f.listeners {
		if port != -1 {
			_ = listener.Close()
		}
	}
}

func fakeConfigPath(args []string) string {
	for i, arg := range args {
		if arg == "-f" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func fakeAppendLog(message string) {
	path := os.Getenv("FAKE_MIHOMO_LOG")
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(file, message)
	_ = file.Close()
}
