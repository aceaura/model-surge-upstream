package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

const (
	defaultEgressTestURL = "https://www.gstatic.com/generate_204"
	egressTestTimeout    = 10 * time.Second
)

// ProfileStore 是固定代理服务所需的仓储能力；接口让服务测试无需数据库。
type ProfileStore interface {
	ListProfiles(context.Context) ([]Profile, error)
	GetProfile(context.Context, string) (Profile, error)
	CreateProfile(context.Context, Profile) (Profile, error)
	UpdateProfile(context.Context, Profile) (Profile, error)
	DeleteProfile(context.Context, string) error
	ProfileRefs(context.Context, string) ([]string, error)
	AccountCounts(context.Context) (map[string]int, error)
	SaveTestResult(context.Context, string, TestResult) error
	ListSubscriptions(context.Context) ([]Subscription, error)
}

// CoreState 是固定代理阶段需要的最小核心接口。订阅 CRUD 刻意不在此接口中，
// 由后续订阅服务在真实核心装配后实现。
type CoreState interface {
	Status() CoreStatus
	NodeState(subID, node string) error
}

type coreNodeTypes interface {
	NodeType(subID, node string) string
}

// EgressSummary 是账号视图使用的无秘密出口摘要。
type EgressSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
	Status  string `json:"status"`
}

// FixedPatch 使用完整 fixed 字段加密码三态：nil 保留，"" 清除，非空替换。
type FixedPatch struct {
	Kind     Kind
	Name     string
	Scheme   string
	Host     string
	Port     int
	Username string
	Password *string
}

// Service 持有含密码的进程内快照，仅供 Pool 取用；所有管理面出口均使用独立
// ProfileView / EgressSummary，避免把秘密序列化到响应或日志。
type Service struct {
	repo    ProfileStore
	pool    *Pool
	core    CoreState
	testURL string

	writeMu sync.Mutex
	mu      sync.RWMutex
	byID    map[string]Profile
	subs    map[string]Subscription
}

// NewService 在启动时加载全部代理与订阅名称。加载失败直接返回，服务不会以
// 半份快照启动。core 可不传，此时核心状态为 disabled，订阅代理失败关闭。
func NewService(ctx context.Context, repo ProfileStore, pool *Pool, testURL string, core ...CoreState) (*Service, error) {
	if pool == nil {
		pool = NewPool(nil)
	}
	if strings.TrimSpace(testURL) == "" {
		testURL = defaultEgressTestURL
	}
	s := &Service{
		repo: repo, pool: pool, testURL: testURL,
		byID: map[string]Profile{}, subs: map[string]Subscription{},
	}
	if len(core) > 0 {
		s.core = core[0]
	}
	if err := s.load(ctx); err != nil {
		return nil, err
	}
	pool.Configure(s.Profile, s.profileState)
	return s, nil
}

// WithCore 连接真实核心状态；不实现或模拟任何订阅写操作。
func (s *Service) WithCore(core CoreState) *Service {
	s.mu.Lock()
	s.core = core
	s.mu.Unlock()
	return s
}

// Pool 返回与该服务快照绑定的 Transport 池，供总装注入消费方。
func (s *Service) Pool() *Pool { return s.pool }

// Profile 返回内部快照的独立副本。调用方不得把该对象直接写入管理面响应。
func (s *Service) Profile(id string) (Profile, bool) {
	s.mu.RLock()
	profile, ok := s.byID[id]
	s.mu.RUnlock()
	return cloneProfile(profile), ok
}

// Status 未装配核心时稳定返回 disabled。
func (s *Service) Status() CoreStatus {
	s.mu.RLock()
	core := s.core
	s.mu.RUnlock()
	if core == nil {
		return CoreStatus{State: CoreDisabled}
	}
	return core.Status()
}

// Summary 实现账号管理面的出口目录能力。
func (s *Service) Summary(id string) *EgressSummary {
	s.mu.RLock()
	profile, ok := s.byID[id]
	subs := s.subs
	core := s.core
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	view := makeProfileView(profile, 0, subs, core)
	return &EgressSummary{
		ID: view.ID, Name: view.Name, Kind: string(view.Kind),
		Summary: view.Summary, Status: string(view.Status),
	}
}

// CreateFixed 校验、落库并刷新进程内快照。
func (s *Service) CreateFixed(ctx context.Context, profile Profile) (ProfileView, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if profile.Kind == "" {
		profile.Kind = KindFixed
	}
	if profile.Kind != KindFixed {
		return ProfileView{}, apperr.New(apperr.InvalidRequest, "kind: 固定代理类型必须为 fixed")
	}
	profile.Name = strings.TrimSpace(profile.Name)
	if err := ValidateFixed(profile); err != nil {
		return ProfileView{}, err
	}
	created, err := s.repo.CreateProfile(ctx, profile)
	if err != nil {
		return ProfileView{}, err
	}
	s.putProfile(created)
	s.pool.Invalidate(created.ID)
	return s.viewOf(created, 0), nil
}

// UpdateFixed 保留不可变字段，应用密码三态，并在有效配置变化后失效缓存。
func (s *Service) UpdateFixed(ctx context.Context, id string, patch FixedPatch) (ProfileView, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	existing, ok := s.Profile(id)
	if !ok {
		return ProfileView{}, apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", id))
	}
	if patch.Kind != "" && patch.Kind != existing.Kind {
		return ProfileView{}, apperr.New(apperr.InvalidRequest, "kind: 命名代理类型不可修改")
	}
	if existing.Kind != KindFixed {
		return ProfileView{}, apperr.New(apperr.InvalidRequest, "kind: 当前服务仅支持编辑固定代理")
	}
	updated := existing
	updated.Name = strings.TrimSpace(patch.Name)
	updated.Scheme = patch.Scheme
	updated.Host = patch.Host
	updated.Port = patch.Port
	updated.Username = patch.Username
	if patch.Password != nil {
		updated.Password = *patch.Password
	}
	if err := ValidateFixed(updated); err != nil {
		return ProfileView{}, err
	}
	saved, err := s.repo.UpdateProfile(ctx, updated)
	if err != nil {
		return ProfileView{}, err
	}
	s.putProfile(saved)
	s.pool.Invalidate(id)
	counts, err := s.repo.AccountCounts(ctx)
	if err != nil {
		return ProfileView{}, err
	}
	return s.viewOf(saved, counts[id]), nil
}

// DeleteProfile 在应用层返回结构化引用列表，数据库外键仍负责并发下的最终
// 保护。订阅代理的删除需连同核心配置事务化，留待订阅服务实现。
func (s *Service) DeleteProfile(ctx context.Context, id string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	profile, ok := s.Profile(id)
	if !ok {
		return apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", id))
	}
	if profile.Kind == KindSubscription {
		return s.deleteSubscriptionProfile(ctx, profile)
	}
	if profile.Kind != KindFixed {
		return apperr.New(apperr.InvalidRequest, "kind: 代理类型无效")
	}
	refs, err := s.repo.ProfileRefs(ctx, id)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return apperr.WithRefs(apperr.New(apperr.InUse,
			"proxy profile is in use: "+strings.Join(refs, ", ")), refs)
	}
	if err := s.repo.DeleteProfile(ctx, id); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.byID, id)
	s.mu.Unlock()
	s.pool.Invalidate(id)
	return nil
}

// ListProfileViews 合并最新仓储列表、账号引用数、订阅名称与核心状态。
func (s *Service) ListProfileViews(ctx context.Context) ([]ProfileView, error) {
	profiles, err := s.repo.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := s.repo.AccountCounts(ctx)
	if err != nil {
		return nil, err
	}
	subs, err := s.subscriptionSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	s.replaceSnapshot(profiles, subs)

	s.mu.RLock()
	core := s.core
	s.mu.RUnlock()
	views := make([]ProfileView, 0, len(profiles))
	for _, profile := range profiles {
		views = append(views, makeProfileView(profile, counts[profile.ID], subs, core))
	}
	sort.SliceStable(views, func(i, j int) bool {
		if views[i].Name == views[j].Name {
			return views[i].ID < views[j].ID
		}
		return views[i].Name < views[j].Name
	})
	return views, nil
}

// GetProfileView 与列表使用同一视图口径。
func (s *Service) GetProfileView(ctx context.Context, id string) (ProfileView, error) {
	views, err := s.ListProfileViews(ctx)
	if err != nil {
		return ProfileView{}, err
	}
	for _, view := range views {
		if view.ID == id {
			return view, nil
		}
	}
	return ProfileView{}, apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", id))
}

// TestProfile 经已保存出口执行一次 GET；网络失败是测试结果而非接口错误，
// 结果脱敏落库并同步到快照。
func (s *Service) TestProfile(ctx context.Context, id string) (TestResult, error) {
	profile, ok := s.Profile(id)
	if !ok {
		return TestResult{}, apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", id))
	}
	started := time.Now().UTC()
	rt, err := s.pool.RoundTripper(id)
	var result TestResult
	if err != nil {
		result = failedTest(started, err, profile.Password)
	} else {
		result = s.runTest(ctx, rt, profile.Password)
	}
	if err := s.repo.SaveTestResult(ctx, id, result); err != nil {
		return TestResult{}, err
	}
	profile.LastTest = cloneTestResult(result)
	s.putProfile(profile)
	return result, nil
}

// TestDraft 使用临时 Transport，不写库也不进入共享缓存。编辑表单密码留空且
// 提供 fallbackID 时，仅在本次测试中复用已保存密码。
func (s *Service) TestDraft(ctx context.Context, draft Profile, fallbackID string) (TestResult, error) {
	if draft.Kind == "" {
		draft.Kind = KindFixed
	}
	if draft.Kind != KindFixed {
		return TestResult{}, apperr.New(apperr.InvalidRequest, "kind: 草稿测试仅支持固定代理")
	}
	draft.Name = strings.TrimSpace(draft.Name)
	if draft.Password == "" && fallbackID != "" {
		fallback, ok := s.Profile(fallbackID)
		if !ok {
			return TestResult{}, apperr.New(apperr.InvalidRequest, "fallback_id: 出口代理不存在")
		}
		draft.Password = fallback.Password
	}
	if err := ValidateFixed(draft); err != nil {
		return TestResult{}, err
	}
	proxyURL, err := effectiveProxyURL(draft)
	if err != nil {
		return TestResult{}, err
	}
	temporary, err := s.pool.newEntry(draft, proxyURL, proxyFingerprint(proxyURL))
	if err != nil {
		return TestResult{}, err
	}
	defer closeEntry(temporary)
	return s.runTest(ctx, temporary.rt, draft.Password), nil
}

func (s *Service) runTest(ctx context.Context, rt http.RoundTripper, password string) TestResult {
	started := time.Now().UTC()
	ctx, cancel := context.WithTimeout(ctx, egressTestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.testURL, nil)
	if err != nil {
		return failedTest(started, err, password)
	}
	resp, err := NewClient(rt, egressTestTimeout).Do(req)
	latency := int(time.Since(started).Milliseconds())
	if err != nil {
		return failedTest(started, err, password)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	result := TestResult{At: started, OK: resp.StatusCode >= 200 && resp.StatusCode < 400, LatencyMS: latency}
	if !result.OK {
		result.Error = fmt.Sprintf("测试 URL 返回 HTTP %d", resp.StatusCode)
	}
	return result
}

func failedTest(started time.Time, err error, password string) TestResult {
	return TestResult{
		At: started, OK: false, LatencyMS: int(time.Since(started).Milliseconds()),
		Error: RedactError(err, password),
	}
}

func (s *Service) profileState(profile Profile) error {
	if profile.Kind == KindFixed {
		return nil
	}
	if profile.Kind != KindSubscription {
		return errors.New("代理类型无效")
	}
	s.mu.RLock()
	core := s.core
	_, subscriptionExists := s.subs[profile.SubscriptionID]
	s.mu.RUnlock()
	if !subscriptionExists {
		return errors.New("订阅不存在")
	}
	if core == nil {
		return errors.New("Mihomo 核心未接入")
	}
	return core.NodeState(profile.SubscriptionID, profile.NodeName)
}

func (s *Service) viewOf(profile Profile, accountCount int) ProfileView {
	s.mu.RLock()
	subs := s.subs
	core := s.core
	s.mu.RUnlock()
	return makeProfileView(profile, accountCount, subs, core)
}

func makeProfileView(profile Profile, accountCount int, subs map[string]Subscription, core CoreState) ProfileView {
	profile = cloneProfile(profile)
	if subscription, ok := subs[profile.SubscriptionID]; ok {
		profile.SubscriptionName = subscription.Name
	}
	_, subscriptionExists := subs[profile.SubscriptionID]
	nodeExists := false
	nodeType := ""
	coreStatus := CoreStatus{State: CoreDisabled}
	if core != nil {
		coreStatus = core.Status()
		if profile.Kind == KindSubscription && subscriptionExists {
			nodeExists = core.NodeState(profile.SubscriptionID, profile.NodeName) == nil
			if types, ok := core.(coreNodeTypes); ok {
				nodeType = types.NodeType(profile.SubscriptionID, profile.NodeName)
			}
		}
	}
	return ProfileView{
		ID: profile.ID, Name: profile.Name, Kind: profile.Kind,
		Scheme: profile.Scheme, Host: profile.Host, Port: profile.Port,
		Username: profile.Username, HasPassword: profile.Password != "",
		SubscriptionID: profile.SubscriptionID, SubscriptionName: profile.SubscriptionName,
		NodeName: profile.NodeName, NodeType: nodeType, Summary: profile.Summary(),
		Status:       profile.Status(coreStatus, subscriptionExists, nodeExists),
		AccountCount: accountCount, LastTest: cloneTestResultPtr(profile.LastTest),
		CreatedAt: profile.CreatedAt, UpdatedAt: profile.UpdatedAt,
	}
}

func (s *Service) load(ctx context.Context) error {
	profiles, err := s.repo.ListProfiles(ctx)
	if err != nil {
		return err
	}
	subs, err := s.subscriptionSnapshot(ctx)
	if err != nil {
		return err
	}
	s.replaceSnapshot(profiles, subs)
	return nil
}

func (s *Service) subscriptionSnapshot(ctx context.Context) (map[string]Subscription, error) {
	subscriptions, err := s.repo.ListSubscriptions(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Subscription, len(subscriptions))
	for _, subscription := range subscriptions {
		out[subscription.ID] = subscription
	}
	return out, nil
}

func (s *Service) replaceSnapshot(profiles []Profile, subs map[string]Subscription) {
	byID := make(map[string]Profile, len(profiles))
	for _, profile := range profiles {
		if subscription, ok := subs[profile.SubscriptionID]; ok {
			profile.SubscriptionName = subscription.Name
		}
		byID[profile.ID] = cloneProfile(profile)
	}
	s.mu.Lock()
	s.byID = byID
	s.subs = subs
	s.mu.Unlock()
}

func (s *Service) putProfile(profile Profile) {
	s.mu.Lock()
	if subscription, ok := s.subs[profile.SubscriptionID]; ok {
		profile.SubscriptionName = subscription.Name
	}
	s.byID[profile.ID] = cloneProfile(profile)
	s.mu.Unlock()
}

func cloneProfile(profile Profile) Profile {
	profile.LastTest = cloneTestResultPtr(profile.LastTest)
	return profile
}

func cloneTestResult(result TestResult) *TestResult {
	return &TestResult{At: result.At, OK: result.OK, LatencyMS: result.LatencyMS, Error: result.Error}
}

func cloneTestResultPtr(result *TestResult) *TestResult {
	if result == nil {
		return nil
	}
	return cloneTestResult(*result)
}
