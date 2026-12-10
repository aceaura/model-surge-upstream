package egress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/internal/egresstest"
)

func TestServiceLoadsSnapshotAndSummary(t *testing.T) {
	store := newServiceStore(serviceProfile("px-saved", "saved", "http", "proxy.example.com", 8080))
	saved := store.profiles["px-saved"]
	saved.Password = "saved-secret"
	store.profiles["px-saved"] = saved
	service, pool := newFixedService(t, store, "http://example.test")
	defer pool.Close()

	profile, ok := service.Profile("px-saved")
	if !ok || profile.Password != "saved-secret" {
		t.Fatalf("loaded profile=%+v ok=%v", profile, ok)
	}
	if _, ok := service.Profile("missing"); ok {
		t.Fatal("missing profile unexpectedly present")
	}
	summary := service.Summary("px-saved")
	if summary == nil || summary.Name != "saved" || summary.Summary != "http proxy.example.com:8080" || summary.Status != string(StatusUntested) {
		t.Fatalf("summary=%+v", summary)
	}
	if service.Summary("missing") != nil || service.Status().State != CoreDisabled {
		t.Fatalf("missing summary or core status=%+v", service.Status())
	}
}

func TestServiceFixedCreateUpdatePasswordAndInvalidate(t *testing.T) {
	store := newServiceStore()
	service, pool := newFixedService(t, store, "http://example.test")
	defer pool.Close()
	ctx := context.Background()

	created, err := service.CreateFixed(ctx, Profile{
		Name: " office ", Scheme: "http", Host: "proxy.example.com", Port: 8080,
		Username: "alice", Password: "first-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Name != "office" || !created.HasPassword || created.Status != StatusUntested {
		t.Fatalf("created view=%+v", created)
	}
	raw, err := json.Marshal(created)
	if err != nil || strings.Contains(string(raw), "first-secret") || strings.Contains(string(raw), "\"password\":") {
		t.Fatalf("view leaked password: %s err=%v", raw, err)
	}
	if _, err := pool.RoundTripper(created.ID); err != nil {
		t.Fatal(err)
	}
	if len(pool.entries) != 1 {
		t.Fatalf("pool entries=%d", len(pool.entries))
	}

	store.refs[created.ID] = []string{"a-account", "z-account"}
	updated, err := service.UpdateFixed(ctx, created.ID, FixedPatch{
		Kind: KindFixed, Name: "renamed", Scheme: "https", Host: "new.example.com", Port: 8443, Username: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	profile, _ := service.Profile(created.ID)
	if profile.Password != "first-secret" || !updated.HasPassword || updated.Name != "renamed" || updated.AccountCount != 2 {
		t.Fatalf("nil password did not preserve: profile=%+v view=%+v", profile, updated)
	}
	if len(pool.entries) != 0 {
		t.Fatal("update did not invalidate cached transport")
	}

	empty := ""
	cleared, err := service.UpdateFixed(ctx, created.ID, FixedPatch{
		Kind: KindFixed, Name: "renamed", Scheme: "https", Host: "new.example.com", Port: 8443, Username: "alice", Password: &empty,
	})
	if err != nil || cleared.HasPassword {
		t.Fatalf("explicit empty password did not clear: %+v err=%v", cleared, err)
	}
	profile, _ = service.Profile(created.ID)
	if profile.Password != "" {
		t.Fatalf("stored password=%q", profile.Password)
	}
	if _, err := service.UpdateFixed(ctx, created.ID, FixedPatch{Kind: KindSubscription}); !apperr.Is(err, apperr.InvalidRequest) {
		t.Fatalf("kind mutation error=%v", err)
	}
	if _, err := service.CreateFixed(ctx, Profile{Kind: KindFixed, Name: "bad", Scheme: "http", Host: "x", Port: 0}); !apperr.Is(err, apperr.InvalidRequest) {
		t.Fatalf("invalid fixed error=%v", err)
	}
}

func TestServiceListViewsAndDeleteRefs(t *testing.T) {
	store := newServiceStore()
	service, pool := newFixedService(t, store, "http://example.test")
	defer pool.Close()
	ctx := context.Background()
	z, err := service.CreateFixed(ctx, Profile{Kind: KindFixed, Name: "z-proxy", Scheme: "http", Host: "z", Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	a, err := service.CreateFixed(ctx, Profile{Kind: KindFixed, Name: "a-proxy", Scheme: "socks5", Host: "a", Port: 1080})
	if err != nil {
		t.Fatal(err)
	}
	store.refs[a.ID] = []string{"z-account", "a-account"}

	views, err := service.ListProfileViews(ctx)
	if err != nil || len(views) != 2 || views[0].ID != a.ID || views[1].ID != z.ID {
		t.Fatalf("views=%+v err=%v", views, err)
	}
	if views[0].AccountCount != 2 || views[0].Summary != "socks5 a:1080" {
		t.Fatalf("decorated view=%+v", views[0])
	}
	if err := service.DeleteProfile(ctx, a.ID); !apperr.Is(err, apperr.InUse) {
		t.Fatalf("delete conflict=%v", err)
	} else {
		var domain *apperr.Error
		if !errors.As(err, &domain) || !slices.Equal(domain.Refs, []string{"a-account", "z-account"}) {
			t.Fatalf("refs=%v", domain.Refs)
		}
	}
	if _, ok := service.Profile(a.ID); !ok {
		t.Fatal("conflicting delete removed snapshot")
	}
	store.refs[a.ID] = nil
	if err := service.DeleteProfile(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := service.Profile(a.ID); ok {
		t.Fatal("deleted profile remained in snapshot")
	}
	if _, err := pool.RoundTripper(a.ID); !apperr.Is(err, apperr.EgressUnavailable) {
		t.Fatalf("deleted transport lookup=%v", err)
	}
	if err := service.DeleteProfile(ctx, a.ID); !apperr.Is(err, apperr.NotFound) {
		t.Fatalf("second delete=%v", err)
	}
}

func TestServiceSavedAndDraftTestsUseRealHTTPProxy(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "test-ok"})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{Username: "alice", Password: "correct-secret"})
	profile := serviceProfile("px-test", "test", "http", "unused", 1)
	profile.Host, profile.Port = mustSplitProxyAddr(proxy.Addr())
	profile.Username, profile.Password = "alice", "correct-secret"
	store := newServiceStore(profile)
	service, pool := newFixedService(t, store, upstream.URL()+"/probe")
	defer pool.Close()
	ctx := context.Background()

	result, err := service.TestProfile(ctx, profile.ID)
	if err != nil || !result.OK || result.At.IsZero() {
		t.Fatalf("saved test=%+v err=%v", result, err)
	}
	if store.saves != 1 || store.profiles[profile.ID].LastTest == nil || !store.profiles[profile.ID].LastTest.OK {
		t.Fatalf("saved results=%d profile=%+v", store.saves, store.profiles[profile.ID])
	}
	if proxy.Count() != 1 || upstream.Count() != 1 {
		t.Fatalf("saved test did not use proxy: proxy=%d upstream=%d", proxy.Count(), upstream.Count())
	}

	draft := profile
	draft.ID, draft.Name, draft.Password = "", "draft", ""
	draftResult, err := service.TestDraft(ctx, draft, profile.ID)
	if err != nil || !draftResult.OK {
		t.Fatalf("draft fallback test=%+v err=%v", draftResult, err)
	}
	if store.saves != 1 || len(store.profiles) != 1 || len(pool.entries) != 1 {
		t.Fatalf("draft test persisted state: saves=%d profiles=%d cache=%d", store.saves, len(store.profiles), len(pool.entries))
	}
	if proxy.Count() != 2 || upstream.Count() != 2 {
		t.Fatalf("draft test did not use proxy: proxy=%d upstream=%d", proxy.Count(), upstream.Count())
	}

	wrong := "wrong-secret"
	if _, err := service.UpdateFixed(ctx, profile.ID, FixedPatch{
		Kind: KindFixed, Name: profile.Name, Scheme: profile.Scheme, Host: profile.Host, Port: profile.Port,
		Username: profile.Username, Password: &wrong,
	}); err != nil {
		t.Fatal(err)
	}
	failed, err := service.TestProfile(ctx, profile.ID)
	if err != nil || failed.OK || failed.Error == "" {
		t.Fatalf("failed test=%+v err=%v", failed, err)
	}
	if strings.Contains(failed.Error, wrong) || strings.Contains(store.profiles[profile.ID].LastTest.Error, wrong) {
		t.Fatalf("test error leaked password: result=%q saved=%q", failed.Error, store.profiles[profile.ID].LastTest.Error)
	}
	if proxy.Count() != 2 || upstream.Count() != 2 {
		t.Fatalf("authentication failure reached upstream: proxy=%d upstream=%d", proxy.Count(), upstream.Count())
	}
}

func TestServiceDraftFailureIsRedactedAndNotSaved(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "must-not-arrive"})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{Username: "alice", Password: "correct-secret"})
	draft := serviceProfile("", "draft", "http", "unused", 1)
	draft.Host, draft.Port = mustSplitProxyAddr(proxy.Addr())
	draft.Username, draft.Password = "alice", "draft-secret"
	store := newServiceStore()
	service, pool := newFixedService(t, store, upstream.URL())
	defer pool.Close()

	result, err := service.TestDraft(context.Background(), draft, "")
	if err != nil || result.OK || result.Error == "" {
		t.Fatalf("draft result=%+v err=%v", result, err)
	}
	if strings.Contains(result.Error, draft.Password) {
		t.Fatalf("draft password leaked: %q", result.Error)
	}
	if store.saves != 0 || len(store.profiles) != 0 || len(pool.entries) != 0 || upstream.Count() != 0 {
		t.Fatalf("draft touched durable/shared state: saves=%d profiles=%d cache=%d upstream=%d", store.saves, len(store.profiles), len(pool.entries), upstream.Count())
	}
	draft.Port = 0
	if _, err := service.TestDraft(context.Background(), draft, ""); !apperr.Is(err, apperr.InvalidRequest) {
		t.Fatalf("invalid draft error=%v", err)
	}
	if _, err := service.TestDraft(context.Background(), draft, "missing"); !apperr.Is(err, apperr.InvalidRequest) {
		t.Fatalf("missing fallback error=%v", err)
	}
}

func TestServiceSubscriptionWithoutCoreFailsClosed(t *testing.T) {
	profile := Profile{ID: "px-node", Name: "node", Kind: KindSubscription, SubscriptionID: "sub-one", NodeName: "node-a", ListenPort: 17890}
	store := newServiceStore(profile)
	store.subs[profile.SubscriptionID] = Subscription{ID: profile.SubscriptionID, Name: "subscription"}
	service, pool := newFixedService(t, store, "http://example.test")
	defer pool.Close()

	views, err := service.ListProfileViews(context.Background())
	if err != nil || len(views) != 1 || views[0].Status != StatusCoreUnavailable || views[0].Summary != "subscription · node-a" {
		t.Fatalf("subscription view=%+v err=%v", views, err)
	}
	rt, err := pool.RoundTripper(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := NewClient(rt, time.Second).Get("http://127.0.0.1:1/never-direct")
	if resp != nil {
		resp.Body.Close()
	}
	if !apperr.Is(err, apperr.EgressUnavailable) || !strings.Contains(fmt.Sprint(err), "核心未接入") {
		t.Fatalf("subscription without core error=%v", err)
	}
}

func TestServiceSubscriptionViewIncludesNodeType(t *testing.T) {
	profile := Profile{ID: "px-node", Name: "node", Kind: KindSubscription, SubscriptionID: "sub-one", NodeName: "node-a", ListenPort: 17890}
	store := newServiceStore(profile)
	store.subs[profile.SubscriptionID] = Subscription{ID: profile.SubscriptionID, Name: "subscription"}
	service, pool := newFixedService(t, store, "http://example.test")
	defer pool.Close()
	service.WithCore(&Core{
		status: CoreStatus{State: CoreReady},
		nodes: coreNodeSnapshot{
			nodes:  map[string]map[string]struct{}{"sub-one": {"node-a": {}}},
			types:  map[string]map[string]string{"sub-one": {"node-a": "Shadowsocks"}},
			groups: map[string]groupSelection{"px-node": {subscriptionID: "sub-one", nodeName: "node-a", now: "sub-one|node-a"}},
		},
	})

	views, err := service.ListProfileViews(context.Background())
	if err != nil || len(views) != 1 || views[0].NodeType != "Shadowsocks" {
		t.Fatalf("subscription view=%+v err=%v", views, err)
	}
	core := &Core{nodes: coreNodeSnapshot{types: map[string]map[string]string{"sub-one": {"node-a": "Trojan"}}}}
	if got := core.NodeType("sub-one", "node-a"); got != "Trojan" {
		t.Fatalf("node type=%q", got)
	}
	if got := core.NodeType("sub-one", "missing"); got != "" {
		t.Fatalf("missing node type=%q", got)
	}
}

func serviceProfile(id, name, scheme, host string, port int) Profile {
	return Profile{ID: id, Name: name, Kind: KindFixed, Scheme: scheme, Host: host, Port: port}
}

func newFixedService(t *testing.T, store *serviceStore, testURL string) (*Service, *Pool) {
	t.Helper()
	pool := NewPool(nil)
	service, err := NewService(context.Background(), store, pool, testURL)
	if err != nil {
		pool.Close()
		t.Fatal(err)
	}
	return service, pool
}

type serviceStore struct {
	profiles map[string]Profile
	subs     map[string]Subscription
	refs     map[string][]string
	saves    int
}

func newServiceStore(profiles ...Profile) *serviceStore {
	s := &serviceStore{profiles: map[string]Profile{}, subs: map[string]Subscription{}, refs: map[string][]string{}}
	for _, profile := range profiles {
		if profile.CreatedAt.IsZero() {
			profile.CreatedAt = time.Now().UTC()
			profile.UpdatedAt = profile.CreatedAt
		}
		s.profiles[profile.ID] = cloneProfile(profile)
	}
	return s
}

func (s *serviceStore) ListProfiles(context.Context) ([]Profile, error) {
	out := make([]Profile, 0, len(s.profiles))
	for _, profile := range s.profiles {
		out = append(out, cloneProfile(profile))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *serviceStore) GetProfile(_ context.Context, id string) (Profile, error) {
	profile, ok := s.profiles[id]
	if !ok {
		return Profile{}, apperr.New(apperr.NotFound, "not found")
	}
	return cloneProfile(profile), nil
}

func (s *serviceStore) CreateProfile(_ context.Context, profile Profile) (Profile, error) {
	for _, existing := range s.profiles {
		if existing.Name == profile.Name {
			return Profile{}, apperr.New(apperr.AlreadyExists, "duplicate")
		}
	}
	if profile.ID == "" {
		profile.ID = newID("px_")
	}
	profile.CreatedAt = time.Now().UTC()
	profile.UpdatedAt = profile.CreatedAt
	s.profiles[profile.ID] = cloneProfile(profile)
	return cloneProfile(profile), nil
}

func (s *serviceStore) UpdateProfile(_ context.Context, profile Profile) (Profile, error) {
	existing, ok := s.profiles[profile.ID]
	if !ok {
		return Profile{}, apperr.New(apperr.NotFound, "not found")
	}
	profile.CreatedAt = existing.CreatedAt
	profile.UpdatedAt = time.Now().UTC()
	s.profiles[profile.ID] = cloneProfile(profile)
	return cloneProfile(profile), nil
}

func (s *serviceStore) DeleteProfile(_ context.Context, id string) error {
	if len(s.refs[id]) > 0 {
		return apperr.WithRefs(apperr.New(apperr.InUse, "in use"), s.refs[id])
	}
	if _, ok := s.profiles[id]; !ok {
		return apperr.New(apperr.NotFound, "not found")
	}
	delete(s.profiles, id)
	return nil
}

func (s *serviceStore) ProfileRefs(_ context.Context, id string) ([]string, error) {
	refs := append([]string(nil), s.refs[id]...)
	sort.Strings(refs)
	return refs, nil
}

func (s *serviceStore) AccountCounts(context.Context) (map[string]int, error) {
	out := map[string]int{}
	for id, refs := range s.refs {
		out[id] = len(refs)
	}
	return out, nil
}

func (s *serviceStore) SaveTestResult(_ context.Context, id string, result TestResult) error {
	profile, ok := s.profiles[id]
	if !ok {
		return apperr.New(apperr.NotFound, "not found")
	}
	result.Error = RedactText(result.Error, profile.Password)
	profile.LastTest = cloneTestResult(result)
	s.profiles[id] = profile
	s.saves++
	return nil
}

func (s *serviceStore) ListSubscriptions(context.Context) ([]Subscription, error) {
	out := make([]Subscription, 0, len(s.subs))
	for _, subscription := range s.subs {
		out = append(out, subscription)
	}
	return out, nil
}
