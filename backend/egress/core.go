package egress

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/ringlog"
)

// CoreConfig 只包含核心自身的部署参数；订阅代理端口由仓储在 PortMin/Max 内分配。
type CoreConfig struct {
	Bin            string
	Dir            string
	ControllerPort int
	PortMin        int
	PortMax        int
}

type coreProcess struct {
	cmd  *exec.Cmd
	wait chan error
}

type coreRequest struct {
	ctx     context.Context
	desired *Desired
	refresh bool
	err     chan error
}

type groupSelection struct {
	subscriptionID string
	nodeName       string
	now            string
}

type coreNodeSnapshot struct {
	nodes  map[string]map[string]struct{}
	types  map[string]map[string]string
	groups map[string]groupSelection
}

// Core 的所有进程操作由 Run 的单一监督循环执行；Apply 只负责串行提交完整 Desired。
type Core struct {
	cfg CoreConfig

	applyMu sync.Mutex
	mu      sync.RWMutex
	status  CoreStatus
	nodes   coreNodeSnapshot
	ctl     *Controller
	started bool

	commands chan coreRequest
	stopCh   chan struct{}
	done     chan struct{}
	stopOnce sync.Once

	startupTimeout   time.Duration
	stopTimeout      time.Duration
	pollInterval     time.Duration
	snapshotInterval time.Duration
	backoffInitial   time.Duration
	backoffMax       time.Duration
}

func NewCore(cfg CoreConfig) *Core {
	if cfg.Bin == "" {
		cfg.Bin = "/usr/local/bin/mihomo"
	}
	if cfg.Dir == "" {
		cfg.Dir = "/var/lib/msu/egress"
	}
	if cfg.ControllerPort == 0 {
		cfg.ControllerPort = 17889
	}
	if cfg.PortMin == 0 {
		cfg.PortMin = 17890
	}
	if cfg.PortMax == 0 {
		cfg.PortMax = 17999
	}
	return &Core{
		cfg:              cfg,
		status:           CoreStatus{State: CoreDisabled},
		nodes:            emptyCoreSnapshot(),
		commands:         make(chan coreRequest),
		stopCh:           make(chan struct{}),
		done:             make(chan struct{}),
		startupTimeout:   10 * time.Second,
		stopTimeout:      5 * time.Second,
		pollInterval:     50 * time.Millisecond,
		snapshotInterval: 60 * time.Second,
		backoffInitial:   time.Second,
		backoffMax:       60 * time.Second,
	}
}

// Run 阻塞至 ctx 取消或 Stop。重复调用是 no-op。
func (c *Core) Run(ctx context.Context) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	c.mu.Unlock()
	defer close(c.done)

	if err := c.validateConfig(); err != nil {
		c.setStatus(CoreStatus{State: CoreError, LastError: RedactError(err)})
		select {
		case <-ctx.Done():
		case <-c.stopCh:
		}
		return
	}
	if err := c.ensureDirs(); err != nil {
		c.setStatus(CoreStatus{State: CoreError, LastError: RedactError(err)})
		select {
		case <-ctx.Done():
		case <-c.stopCh:
		}
		return
	}

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &coreSupervisor{
		core: c, ctx: runCtx, backoff: c.backoffInitial, nodes: emptyCoreSnapshot(),
	}
	ticker := time.NewTicker(c.snapshotInterval)
	defer ticker.Stop()
	defer s.stop()

	for {
		var processWait <-chan error
		if s.proc != nil {
			processWait = s.proc.wait
		}
		select {
		case req := <-c.commands:
			if req.refresh {
				req.err <- s.refresh(req.ctx)
			} else {
				req.err <- s.apply(req.ctx, *req.desired)
			}
		case err := <-processWait:
			s.processExited(err)
		case <-s.retryC:
			s.retryC = nil
			s.retryTimer = nil
			if s.enabled && s.proc == nil {
				_ = s.start(runCtx)
			}
		case <-ticker.C:
			if s.proc != nil && s.Status().State == CoreReady {
				refreshCtx, cancelRefresh := context.WithTimeout(runCtx, 15*time.Second)
				_ = s.refresh(refreshCtx)
				cancelRefresh()
			}
		case <-c.stopCh:
			return
		case <-ctx.Done():
			return
		}
	}
}

// Apply 串行应用完整配置。校验失败不重载；运行中重载失败会恢复 active.yaml。
func (c *Core) Apply(ctx context.Context, d Desired) error {
	c.applyMu.Lock()
	defer c.applyMu.Unlock()
	c.mu.RLock()
	started := c.started
	c.mu.RUnlock()
	if !started {
		return errors.New("egress: core supervisor is not running")
	}
	req := coreRequest{ctx: ctx, desired: &d, err: make(chan error, 1)}
	select {
	case c.commands <- req:
	case <-c.done:
		return errors.New("egress: core supervisor is stopped")
	case <-c.stopCh:
		return errors.New("egress: core supervisor is stopping")
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-req.err:
		return err
	case <-c.done:
		return errors.New("egress: core supervisor stopped during apply")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop 先请求终止，5 秒（测试中可缩短）后强杀；Wait 已始终回收子进程。
func (c *Core) Stop() {
	c.mu.RLock()
	started := c.started
	c.mu.RUnlock()
	if !started {
		return
	}
	c.stopOnce.Do(func() { close(c.stopCh) })
	<-c.done
}

func (c *Core) Status() CoreStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	status := c.status
	if status.StartedAt != nil {
		at := *status.StartedAt
		status.StartedAt = &at
	}
	return status
}

func (c *Core) NodeState(subID, node string) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.status.State != CoreReady {
		return errors.New("核心未就绪")
	}
	nodes, ok := c.nodes.nodes[subID]
	if !ok {
		return errors.New("订阅不在核心快照中")
	}
	if _, ok := nodes[node]; !ok {
		return fmt.Errorf("节点 %s 已失效", node)
	}
	foundGroup := false
	for _, group := range c.nodes.groups {
		if group.subscriptionID != subID || group.nodeName != node {
			continue
		}
		foundGroup = true
		if group.now != subID+"|"+node {
			return fmt.Errorf("节点 %s 未固定在预期代理组", node)
		}
	}
	if !foundGroup {
		return fmt.Errorf("节点 %s 没有对应的固定代理组", node)
	}
	return nil
}

func (c *Core) NodeType(subID, node string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.nodes.types[subID][node]
}

// Provider/UpdateProvider/Delay 给 Service 提供不暴露控制器 secret 的受控入口。
func (c *Core) Provider(ctx context.Context, subID string) (ProviderInfo, error) {
	ctl, err := c.readyController()
	if err != nil {
		return ProviderInfo{}, err
	}
	return ctl.Provider(ctx, subID)
}

func (c *Core) UpdateProvider(ctx context.Context, subID string) error {
	ctl, err := c.readyController()
	if err != nil {
		return err
	}
	if err := ctl.UpdateProvider(ctx, subID); err != nil {
		return err
	}
	return c.RefreshNodes(ctx)
}

func (c *Core) Delay(ctx context.Context, provider, name, testURL string, timeout time.Duration) (int, error) {
	ctl, err := c.readyController()
	if err != nil {
		return 0, err
	}
	return ctl.Delay(ctx, provider, name, testURL, timeout)
}

func (c *Core) RefreshNodes(ctx context.Context) error {
	req := coreRequest{ctx: ctx, refresh: true, err: make(chan error, 1)}
	select {
	case c.commands <- req:
	case <-c.done:
		return errors.New("egress: core supervisor is stopped")
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-req.err:
		return err
	case <-c.done:
		return errors.New("egress: core supervisor is stopped")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Core) readyController() (*Controller, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.status.State != CoreReady || c.ctl == nil {
		return nil, errors.New("egress: core is not ready")
	}
	return c.ctl, nil
}

func (c *Core) validateConfig() error {
	if c.cfg.Bin == "" || c.cfg.Dir == "" {
		return errors.New("egress: mihomo binary and data directory are required")
	}
	if c.cfg.ControllerPort < 1 || c.cfg.ControllerPort > 65535 {
		return fmt.Errorf("egress: invalid controller port %d", c.cfg.ControllerPort)
	}
	if c.cfg.PortMin < 1 || c.cfg.PortMax > 65535 || c.cfg.PortMin > c.cfg.PortMax {
		return fmt.Errorf("egress: invalid listener port range %d-%d", c.cfg.PortMin, c.cfg.PortMax)
	}
	return nil
}

func (c *Core) ensureDirs() error {
	for _, dir := range []string{c.cfg.Dir, filepath.Join(c.cfg.Dir, "providers")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("egress: create private directory: %w", err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("egress: secure private directory: %w", err)
		}
	}
	return nil
}

func (c *Core) setStatus(status CoreStatus) {
	c.mu.Lock()
	c.status = status
	c.mu.Unlock()
}

func (c *Core) setController(ctl *Controller) {
	c.mu.Lock()
	c.ctl = ctl
	c.mu.Unlock()
}

func (c *Core) setNodes(nodes coreNodeSnapshot) {
	c.mu.Lock()
	c.nodes = nodes
	c.mu.Unlock()
}

func emptyCoreSnapshot() coreNodeSnapshot {
	return coreNodeSnapshot{nodes: map[string]map[string]struct{}{}, types: map[string]map[string]string{}, groups: map[string]groupSelection{}}
}

type coreSupervisor struct {
	core       *Core
	ctx        context.Context
	proc       *coreProcess
	desired    Desired
	enabled    bool
	secret     string
	controller *Controller
	version    string
	startedAt  *time.Time

	backoff    time.Duration
	retryTimer *time.Timer
	retryC     <-chan time.Time
	nodes      coreNodeSnapshot
}

func (s *coreSupervisor) Status() CoreStatus { return s.core.Status() }

func (s *coreSupervisor) apply(ctx context.Context, d Desired) error {
	if len(d.Subscriptions) == 0 {
		s.cancelRetry()
		s.terminate()
		s.enabled = false
		s.desired = Desired{}
		s.secret = ""
		s.controller = nil
		s.version = ""
		s.startedAt = nil
		s.nodes = emptyCoreSnapshot()
		s.core.setController(nil)
		s.core.setNodes(emptyCoreSnapshot())
		s.core.setStatus(CoreStatus{State: CoreDisabled})
		return nil
	}

	if s.proc == nil {
		s.cancelRetry()
		s.enabled = true
		s.desired = cloneDesired(d)
		return s.start(ctx)
	}

	candidatePath, err := s.writeCandidate(ctx, d)
	if err != nil {
		s.recordApplyError(err)
		return err
	}
	activePath := filepath.Join(s.core.cfg.Dir, "active.yaml")
	if changes, ok := selectionOnlyChanges(s.desired, d); ok {
		err = s.applySelections(ctx, candidatePath, activePath, d, changes)
		if err != nil {
			s.recordApplyError(err)
		}
		return err
	}
	version, err := s.reloadAndVerify(ctx, candidatePath, d)
	if err == nil {
		var nodes coreNodeSnapshot
		nodes, err = s.fetchSnapshot(ctx, d)
		if err == nil {
			if err = replaceFile(candidatePath, activePath); err == nil {
				s.desired = cloneDesired(d)
				s.enabled = true
				s.version = version
				s.nodes = nodes
				s.backoff = s.core.backoffInitial
				s.core.setNodes(nodes)
				s.setReady()
				return nil
			}
		}
	}

	original := err
	rollbackCtx, cancelRollback := context.WithTimeout(s.ctx, s.core.startupTimeout)
	defer cancelRollback()
	rollbackErr := s.controller.Reload(rollbackCtx, activePath)
	if rollbackErr == nil {
		_, rollbackErr = s.waitReady(rollbackCtx, s.desired)
	}
	if rollbackErr != nil {
		original = fmt.Errorf("%v; rollback failed: %w", original, rollbackErr)
	}
	s.recordApplyError(original)
	return original
}

type selectionChange struct {
	before string
	after  string
}

func selectionOnlyChanges(before, after Desired) (map[string]selectionChange, bool) {
	if len(before.Subscriptions) != len(after.Subscriptions) {
		return nil, false
	}
	subscriptions := make(map[string]Subscription, len(before.Subscriptions))
	for _, subscription := range before.Subscriptions {
		subscriptions[subscription.ID] = subscription
	}
	for _, subscription := range after.Subscriptions {
		previous, ok := subscriptions[subscription.ID]
		if !ok || previous.URL != subscription.URL || previous.AutoUpdate != subscription.AutoUpdate || previous.IntervalMinutes != subscription.IntervalMinutes {
			return nil, false
		}
	}
	beforeProfiles := make(map[string]Profile)
	afterProfiles := make(map[string]Profile)
	for _, profile := range before.Profiles {
		if profile.Kind == KindSubscription {
			beforeProfiles[profile.ID] = profile
		}
	}
	for _, profile := range after.Profiles {
		if profile.Kind == KindSubscription {
			afterProfiles[profile.ID] = profile
		}
	}
	if len(beforeProfiles) != len(afterProfiles) {
		return nil, false
	}
	changes := make(map[string]selectionChange)
	for id, profile := range afterProfiles {
		previous, ok := beforeProfiles[id]
		if !ok || previous.ListenPort != profile.ListenPort || previous.SubscriptionID != profile.SubscriptionID {
			return nil, false
		}
		if previous.NodeName != profile.NodeName {
			changes[id] = selectionChange{
				before: previous.SubscriptionID + "|" + previous.NodeName,
				after:  profile.SubscriptionID + "|" + profile.NodeName,
			}
		}
	}
	return changes, true
}

func (s *coreSupervisor) applySelections(ctx context.Context, candidatePath, activePath string, d Desired, changes map[string]selectionChange) error {
	applied := make([]string, 0, len(changes))
	rollback := func() error {
		var result error
		for _, id := range applied {
			if err := s.controller.Select(ctx, id, changes[id].before); err != nil {
				result = errors.Join(result, err)
			}
		}
		return result
	}
	fail := func(cause error) error {
		if rollbackErr := rollback(); rollbackErr != nil {
			return fmt.Errorf("%w; selection rollback: %v", cause, rollbackErr)
		}
		return cause
	}
	for id, change := range changes {
		if err := s.controller.Select(ctx, id, change.after); err != nil {
			return fail(err)
		}
		applied = append(applied, id)
	}
	nodes, err := s.fetchSnapshot(ctx, d)
	if err == nil {
		for _, p := range d.Profiles {
			if p.Kind != KindSubscription {
				continue
			}
			if got, want := nodes.groups[p.ID].now, p.SubscriptionID+"|"+p.NodeName; got != want {
				err = fmt.Errorf("egress: proxy group %s selected %q instead of requested node", p.ID, got)
				break
			}
		}
	}
	if err == nil {
		err = replaceFile(candidatePath, activePath)
	}
	if err != nil {
		return fail(err)
	}
	s.desired = cloneDesired(d)
	s.enabled = true
	s.nodes = nodes
	s.backoff = s.core.backoffInitial
	s.core.setNodes(nodes)
	s.setReady()
	return nil
}

func (s *coreSupervisor) start(ctx context.Context) error {
	if !s.enabled {
		return nil
	}
	s.cancelRetry()
	s.setStarting()
	secret, err := randomSecret()
	if err != nil {
		return s.startFailed(err)
	}
	s.secret = secret
	s.controller = NewController(s.core.cfg.ControllerPort, secret)
	s.core.setController(s.controller)
	candidate, err := s.writeCandidate(ctx, s.desired)
	if err != nil {
		return s.startFailed(err)
	}
	activePath := filepath.Join(s.core.cfg.Dir, "active.yaml")
	if err := replaceFile(candidate, activePath); err != nil {
		return s.startFailed(err)
	}
	if err := s.startProcess(activePath); err != nil {
		return s.startFailed(err)
	}
	version, err := s.waitReady(ctx, s.desired)
	if err == nil {
		var nodes coreNodeSnapshot
		nodes, err = s.fetchSnapshot(ctx, s.desired)
		if err == nil {
			s.version = version
			s.nodes = nodes
			s.backoff = s.core.backoffInitial
			s.core.setNodes(nodes)
			s.setReady()
			return nil
		}
	}
	s.terminate()
	return s.startFailed(err)
}

func (s *coreSupervisor) writeCandidate(ctx context.Context, d Desired) (string, error) {
	d.Secret = s.secret
	if d.ControllerPort == 0 {
		d.ControllerPort = s.core.cfg.ControllerPort
	}
	data, err := Render(d)
	if err != nil {
		return "", err
	}
	path := filepath.Join(s.core.cfg.Dir, "candidate.yaml")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("egress: write candidate config: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", fmt.Errorf("egress: secure candidate config: %w", err)
	}
	cmd := exec.CommandContext(ctx, s.core.cfg.Bin, "-t", "-d", s.core.cfg.Dir, "-f", path)
	// 校验输出可能回显 provider 节点凭据，不进入 error/ringlog。
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("egress: mihomo candidate validation failed: %w", err)
	}
	return path, nil
}

func (s *coreSupervisor) startProcess(activePath string) error {
	cmd := exec.CommandContext(s.ctx, s.core.cfg.Bin, "-d", s.core.cfg.Dir, "-f", activePath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("egress: mihomo stdout: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("egress: mihomo stderr: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("egress: start mihomo: %w", err)
	}
	proc := &coreProcess{cmd: cmd, wait: make(chan error, 1)}
	s.proc = proc
	now := time.Now()
	s.startedAt = &now
	s.scanOutput(stdout)
	s.scanOutput(stderr)
	go func() { proc.wait <- cmd.Wait() }()
	return nil
}

func (s *coreSupervisor) scanOutput(reader interface{ Read([]byte) (int, error) }) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	go func() {
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) != "" {
				ringlog.Push(ringlog.LevelWarn, "mihomo", "mihomo output suppressed: raw core output may contain subscription or node credentials")
			}
		}
	}()
}

func (s *coreSupervisor) reloadAndVerify(ctx context.Context, path string, d Desired) (string, error) {
	if err := s.controller.Reload(ctx, path); err != nil {
		return "", err
	}
	return s.waitReady(ctx, d)
}

func (s *coreSupervisor) waitReady(ctx context.Context, d Desired) (string, error) {
	waitCtx, cancel := context.WithTimeout(ctx, s.core.startupTimeout)
	defer cancel()
	var lastErr error
	for {
		version, err := s.controller.Version(waitCtx)
		if err == nil {
			err = checkListeners(waitCtx, d.Profiles)
		}
		if err == nil {
			return version, nil
		}
		lastErr = err
		select {
		case <-waitCtx.Done():
			if lastErr != nil {
				return "", fmt.Errorf("egress: mihomo readiness failed: %w", lastErr)
			}
			return "", fmt.Errorf("egress: mihomo readiness failed: %w", waitCtx.Err())
		case <-time.After(s.core.pollInterval):
		}
	}
}

func checkListeners(ctx context.Context, profiles []Profile) error {
	for _, p := range profiles {
		if p.Kind != KindSubscription {
			continue
		}
		address := net.JoinHostPort("127.0.0.1", strconv.Itoa(p.ListenPort))
		dialer := net.Dialer{Timeout: 200 * time.Millisecond}
		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return fmt.Errorf("listener %s is unavailable", p.ID)
		}
		_ = conn.Close()
	}
	return nil
}

func (s *coreSupervisor) fetchSnapshot(ctx context.Context, d Desired) (coreNodeSnapshot, error) {
	providers, err := s.controller.Providers(ctx)
	if err != nil {
		return coreNodeSnapshot{}, err
	}
	snapshot := emptyCoreSnapshot()
	for _, sub := range d.Subscriptions {
		provider, ok := providers[sub.ID]
		if !ok {
			return coreNodeSnapshot{}, fmt.Errorf("egress: provider %s missing after apply", sub.ID)
		}
		set := make(map[string]struct{}, len(provider.Nodes))
		types := make(map[string]string, len(provider.Nodes))
		for _, node := range provider.Nodes {
			set[node.Name] = struct{}{}
			types[node.Name] = node.Type
		}
		snapshot.nodes[sub.ID] = set
		snapshot.types[sub.ID] = types
	}
	for _, p := range d.Profiles {
		if p.Kind != KindSubscription {
			continue
		}
		proxy, err := s.controller.Proxy(ctx, p.ID)
		if err != nil {
			return coreNodeSnapshot{}, err
		}
		snapshot.groups[p.ID] = groupSelection{subscriptionID: p.SubscriptionID, nodeName: p.NodeName, now: proxy.Now}
	}
	return snapshot, nil
}

func (s *coreSupervisor) refresh(ctx context.Context) error {
	if s.proc == nil || s.controller == nil || !s.enabled {
		return errors.New("egress: core is not running")
	}
	nodes, err := s.fetchSnapshot(ctx, s.desired)
	if err != nil {
		s.recordApplyError(err)
		return err
	}
	s.nodes = nodes
	s.core.setNodes(nodes)
	s.setReady()
	return nil
}

func (s *coreSupervisor) processExited(err error) {
	s.proc = nil
	s.version = ""
	s.startedAt = nil
	s.secret = ""
	s.controller = nil
	s.core.setController(nil)
	if !s.enabled {
		s.core.setStatus(CoreStatus{State: CoreDisabled})
		return
	}
	message := "mihomo exited"
	if err != nil {
		message += ": " + RedactError(err, s.secret)
	}
	s.scheduleRetry(errors.New(message))
}

func (s *coreSupervisor) startFailed(err error) error {
	s.version = ""
	s.startedAt = nil
	s.scheduleRetry(err)
	return err
}

func (s *coreSupervisor) scheduleRetry(err error) {
	if !s.enabled {
		s.core.setStatus(CoreStatus{State: CoreError, LastError: RedactError(err)})
		return
	}
	s.core.setStatus(CoreStatus{State: CoreError, LastError: RedactError(err, s.secret)})
	if s.retryTimer != nil {
		return
	}
	delay := s.backoff
	if delay <= 0 {
		delay = time.Second
	}
	s.retryTimer = time.NewTimer(delay)
	s.retryC = s.retryTimer.C
	s.backoff *= 2
	if s.backoff > s.core.backoffMax {
		s.backoff = s.core.backoffMax
	}
}

func (s *coreSupervisor) cancelRetry() {
	if s.retryTimer != nil {
		s.retryTimer.Stop()
		s.retryTimer = nil
		s.retryC = nil
	}
}

func (s *coreSupervisor) terminate() {
	if s.proc == nil {
		return
	}
	proc := s.proc
	s.proc = nil
	if proc.cmd.Process != nil {
		err := proc.cmd.Process.Signal(syscall.SIGTERM)
		if err != nil {
			_ = proc.cmd.Process.Kill()
		}
	}
	timer := time.NewTimer(s.core.stopTimeout)
	defer timer.Stop()
	select {
	case <-proc.wait:
	case <-timer.C:
		if proc.cmd.Process != nil {
			_ = proc.cmd.Process.Kill()
		}
		<-proc.wait
	}
	s.controller = nil
	s.secret = ""
	s.version = ""
	s.startedAt = nil
	s.core.setController(nil)
}

func (s *coreSupervisor) stop() {
	s.cancelRetry()
	s.terminate()
	s.enabled = false
	s.nodes = emptyCoreSnapshot()
	s.core.setNodes(emptyCoreSnapshot())
	s.core.setStatus(CoreStatus{State: CoreDisabled})
}

func (s *coreSupervisor) setStarting() {
	s.core.setStatus(CoreStatus{State: CoreStarting, Version: s.version, StartedAt: s.startedAt})
}

func (s *coreSupervisor) setReady() {
	s.core.setStatus(CoreStatus{State: CoreReady, Version: s.version, StartedAt: s.startedAt})
}

func (s *coreSupervisor) recordApplyError(err error) {
	state := CoreError
	if s.proc != nil {
		state = CoreReady
	}
	secrets := []string{s.secret}
	for _, sub := range s.desired.Subscriptions {
		secrets = append(secrets, sub.URL)
	}
	s.core.setStatus(CoreStatus{
		State: state, Version: s.version, StartedAt: s.startedAt, LastError: RedactError(err, secrets...),
	})
}

func randomSecret() (string, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", fmt.Errorf("egress: generate controller secret: %w", err)
	}
	return hex.EncodeToString(entropy[:]), nil
}

func cloneDesired(d Desired) Desired {
	d.Subscriptions = append([]Subscription(nil), d.Subscriptions...)
	d.Profiles = append([]Profile(nil), d.Profiles...)
	return d
}

func replaceFile(source, destination string) error {
	if runtime.GOOS == "windows" {
		if err := os.Remove(destination); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("egress: replace active config: %w", err)
		}
	}
	if err := os.Rename(source, destination); err != nil {
		return fmt.Errorf("egress: replace active config: %w", err)
	}
	if err := os.Chmod(destination, 0o600); err != nil {
		return fmt.Errorf("egress: secure active config: %w", err)
	}
	return nil
}
