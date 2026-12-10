package egress

import (
	"context"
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
	testURL string

	writeMu sync.Mutex
	mu      sync.RWMutex
	byID    map[string]Profile
}

// NewService 在启动时加载全部固定代理。加载失败直接返回，服务不会以半份快照启动。
func NewService(ctx context.Context, repo ProfileStore, pool *Pool, testURL string) (*Service, error) {
	if pool == nil {
		pool = NewPool(nil)
	}
	if strings.TrimSpace(testURL) == "" {
		testURL = defaultEgressTestURL
	}
	s := &Service{repo: repo, pool: pool, testURL: testURL, byID: map[string]Profile{}}
	if err := s.load(ctx); err != nil {
		return nil, err
	}
	pool.Configure(s.Profile)
	return s, nil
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

// Summary 实现账号管理面的出口目录能力。
func (s *Service) Summary(id string) *EgressSummary {
	profile, ok := s.Profile(id)
	if !ok {
		return nil
	}
	view := makeProfileView(profile, 0)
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
	return makeProfileView(created, 0), nil
}

// UpdateFixed 保留不可变字段，应用密码三态，并在有效配置变化后失效缓存。
func (s *Service) UpdateFixed(ctx context.Context, id string, patch FixedPatch) (ProfileView, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	existing, ok := s.Profile(id)
	if !ok {
		return ProfileView{}, apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", id))
	}
	if patch.Kind != "" && patch.Kind != KindFixed {
		return ProfileView{}, apperr.New(apperr.InvalidRequest, "kind: 命名代理类型不可修改")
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
	return makeProfileView(saved, counts[id]), nil
}

// DeleteProfile 在应用层返回结构化引用列表，数据库外键仍负责并发下的最终保护。
func (s *Service) DeleteProfile(ctx context.Context, id string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if _, ok := s.Profile(id); !ok {
		return apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", id))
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

// ListProfileViews 合并最新仓储列表与账号引用数。
func (s *Service) ListProfileViews(ctx context.Context) ([]ProfileView, error) {
	profiles, err := s.repo.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := s.repo.AccountCounts(ctx)
	if err != nil {
		return nil, err
	}
	s.replaceSnapshot(profiles)

	views := make([]ProfileView, 0, len(profiles))
	for _, profile := range profiles {
		views = append(views, makeProfileView(profile, counts[profile.ID]))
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

func makeProfileView(profile Profile, accountCount int) ProfileView {
	profile = cloneProfile(profile)
	profile.Kind = KindFixed
	return ProfileView{
		ID: profile.ID, Name: profile.Name, Kind: KindFixed,
		Scheme: profile.Scheme, Host: profile.Host, Port: profile.Port,
		Username: profile.Username, HasPassword: profile.Password != "",
		Summary: profile.Summary(), Status: profile.Status(), AccountCount: accountCount,
		LastTest:  cloneTestResultPtr(profile.LastTest),
		CreatedAt: profile.CreatedAt, UpdatedAt: profile.UpdatedAt,
	}
}

func (s *Service) load(ctx context.Context) error {
	profiles, err := s.repo.ListProfiles(ctx)
	if err != nil {
		return err
	}
	s.replaceSnapshot(profiles)
	return nil
}

func (s *Service) replaceSnapshot(profiles []Profile) {
	byID := make(map[string]Profile, len(profiles))
	for _, profile := range profiles {
		profile.Kind = KindFixed
		byID[profile.ID] = cloneProfile(profile)
	}
	s.mu.Lock()
	s.byID = byID
	s.mu.Unlock()
}

func (s *Service) putProfile(profile Profile) {
	profile.Kind = KindFixed
	s.mu.Lock()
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
