package egress

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

func TestSubscriptionServiceCreateRollsBackApplyAndProviderFailures(t *testing.T) {
	const subscriptionURL = "https://sub.example.com/feed?token=create-secret"
	tests := []struct {
		name             string
		configure        func(*subscriptionServiceCore)
		wantRefreshCalls int
	}{
		{
			name: "apply failure",
			configure: func(core *subscriptionServiceCore) {
				core.applyErrs = []error{errors.New("应用配置失败: " + subscriptionURL), nil}
			},
		},
		{
			name: "provider fetch failure",
			configure: func(core *subscriptionServiceCore) {
				core.refreshErr = errors.New("拉取订阅失败: " + subscriptionURL)
			},
			wantRefreshCalls: 1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := newSubscriptionServiceStore()
			core := newSubscriptionServiceCore()
			test.configure(core)
			service := newSubscriptionServiceForTest(t, store, core)

			_, err := service.CreateSubscription(context.Background(), Subscription{
				Name: "  new subscription  ", URL: subscriptionURL,
			})
			if !apperr.Is(err, apperr.InvalidRequest) {
				t.Fatalf("CreateSubscription error = %v, want invalid_request", err)
			}
			assertSubscriptionServiceRedacted(t, err.Error(), subscriptionURL, "create-secret", "/feed")
			if len(store.subs) != 0 {
				t.Fatalf("subscription remained after rollback: %+v", store.subs)
			}
			applies := core.appliedDesired()
			if len(applies) != 2 {
				t.Fatalf("Apply calls = %d, want candidate and rollback", len(applies))
			}
			if len(applies[0].Subscriptions) != 1 || applies[0].Subscriptions[0].URL != subscriptionURL || applies[0].Subscriptions[0].IntervalMinutes != 1440 {
				t.Fatalf("candidate Desired = %+v", applies[0])
			}
			if len(applies[1].Subscriptions) != 0 || len(applies[1].Profiles) != 0 {
				t.Fatalf("rollback Desired = %+v, want empty", applies[1])
			}
			if core.refreshCalls != test.wantRefreshCalls {
				t.Fatalf("RefreshProvider calls = %d, want %d", core.refreshCalls, test.wantRefreshCalls)
			}
			if got := core.providerCallCount(); got != 0 {
				t.Fatalf("Provider calls = %d, want explicit refresh only", got)
			}
			if len(store.updateResults) != 0 {
				t.Fatalf("failed create saved update results: %+v", store.updateResults)
			}
		})
	}
}

func TestSubscriptionServiceCreateRefreshesProviderBeforeAcceptingNodes(t *testing.T) {
	store := newSubscriptionServiceStore()
	core := newSubscriptionServiceCore()
	core.providers["sub-created-1"] = ProviderInfo{Nodes: []ProviderNode{{Name: "node-a"}, {Name: "node-b"}}}
	service := newSubscriptionServiceForTest(t, store, core)

	view, err := service.CreateSubscription(context.Background(), Subscription{
		Name: "new subscription", URL: "https://sub.example.com/feed",
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.NodeCount != 2 || view.UpdatedOKAt == nil {
		t.Fatalf("created view = %+v", view)
	}
	if core.refreshCalls != 1 || core.providerCallCount() != 0 {
		t.Fatalf("refresh calls = %d, direct provider calls = %d", core.refreshCalls, core.providerCallCount())
	}
	if len(store.updateResults) != 1 {
		t.Fatalf("SaveUpdateResult calls = %d, want 1", len(store.updateResults))
	}
}

func TestSubscriptionServiceUpdateNilURLPreservesURL(t *testing.T) {
	const oldURL = "https://old.example.com/feed?token=old-secret"
	okAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	store := newSubscriptionServiceStore()
	store.subs["sub-one"] = Subscription{
		ID: "sub-one", Name: "old-name", URL: oldURL, IntervalMinutes: 30,
		NodeCount: 4, UpdatedOKAt: &okAt,
	}
	core := newSubscriptionServiceCore()
	service := newSubscriptionServiceForTest(t, store, core)

	view, err := service.UpdateSubscription(context.Background(), "sub-one", SubscriptionPatch{
		Name: "  renamed  ", URL: nil, AutoUpdate: true, IntervalMinutes: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Name != "renamed" || !view.HasURL || view.URLHost != "old.example.com" || !view.AutoUpdate || view.IntervalMinutes != 60 {
		t.Fatalf("updated view = %+v", view)
	}
	got := store.subs["sub-one"]
	if got.URL != oldURL || got.NodeCount != 4 || got.UpdatedOKAt == nil || !got.UpdatedOKAt.Equal(okAt) {
		t.Fatalf("nil URL changed preserved fields: %+v", got)
	}
	if calls := core.providerCallCount(); calls != 0 {
		t.Fatalf("Provider called %d times without URL change", calls)
	}
	applies := core.appliedDesired()
	if len(applies) != 1 || len(applies[0].Subscriptions) != 1 || applies[0].Subscriptions[0].URL != oldURL {
		t.Fatalf("Apply Desired = %+v", applies)
	}
	if len(store.updateResults) != 0 {
		t.Fatalf("unchanged URL unexpectedly refreshed provider: %+v", store.updateResults)
	}
}

func TestSubscriptionServiceUpdateURLFailureRestoresStoreAndCore(t *testing.T) {
	const oldURL = "https://old.example.com/feed?token=old-secret"
	const newURL = "https://new.example.com/other-feed?token=new-secret"
	okAt := time.Date(2026, time.February, 3, 4, 5, 6, 0, time.UTC)
	store := newSubscriptionServiceStore()
	store.subs["sub-one"] = Subscription{
		ID: "sub-one", Name: "old-name", URL: oldURL, AutoUpdate: true,
		IntervalMinutes: 30, NodeCount: 2, UpdatedOKAt: &okAt,
	}
	core := newSubscriptionServiceCore()
	core.refreshErr = fmt.Errorf("拉取 %s 失败；旧配置为 %s", newURL, oldURL)
	service := newSubscriptionServiceForTest(t, store, core)

	_, err := service.UpdateSubscription(context.Background(), "sub-one", SubscriptionPatch{
		Name: "new-name", URL: subscriptionServiceStringPtr(newURL), AutoUpdate: false, IntervalMinutes: 60,
	})
	if !apperr.Is(err, apperr.InvalidRequest) {
		t.Fatalf("UpdateSubscription error = %v, want invalid_request", err)
	}
	assertSubscriptionServiceRedacted(t, err.Error(), oldURL, newURL, "old-secret", "new-secret", "/feed", "/other-feed")
	got := store.subs["sub-one"]
	if got.Name != "old-name" || got.URL != oldURL || !got.AutoUpdate || got.IntervalMinutes != 30 || got.NodeCount != 2 || got.UpdatedOKAt == nil || !got.UpdatedOKAt.Equal(okAt) {
		t.Fatalf("subscription was not restored: %+v", got)
	}
	if cached := service.subs["sub-one"]; cached.Name != "old-name" || cached.URL != oldURL {
		t.Fatalf("service snapshot was not preserved: %+v", cached)
	}
	applies := core.appliedDesired()
	if len(applies) != 2 {
		t.Fatalf("Apply calls = %d, want candidate and rollback", len(applies))
	}
	if got := applies[0].Subscriptions; len(got) != 1 || got[0].Name != "new-name" || got[0].URL != newURL {
		t.Fatalf("candidate Desired = %+v", applies[0])
	}
	if got := applies[1].Subscriptions; len(got) != 1 || got[0].Name != "old-name" || got[0].URL != oldURL {
		t.Fatalf("rollback Desired = %+v", applies[1])
	}
	if len(store.updateResults) != 0 {
		t.Fatalf("failed provider fetch saved success metadata: %+v", store.updateResults)
	}
}

func TestSubscriptionServiceRefreshFailurePreservesNodesAndRecordsRedactedError(t *testing.T) {
	const subscriptionURL = "https://refresh.example.com/feed?token=refresh-secret"
	okAt := time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC)
	store := newSubscriptionServiceStore()
	store.subs["sub-one"] = Subscription{
		ID: "sub-one", Name: "subscription", URL: subscriptionURL, IntervalMinutes: 30,
		NodeCount: 2, UpdatedOKAt: &okAt,
	}
	core := newSubscriptionServiceCore()
	core.providers["sub-one"] = ProviderInfo{Nodes: []ProviderNode{{Name: "node-a"}, {Name: "node-b"}}}
	core.refreshErr = errors.New("拉取 " + subscriptionURL + " 失败，token=refresh-secret")
	service := newSubscriptionServiceForTest(t, store, core)

	view, err := service.RefreshSubscription(context.Background(), "sub-one")
	if !apperr.Is(err, apperr.UpstreamUnavailable) {
		t.Fatalf("RefreshSubscription error = %v, want upstream_unavailable", err)
	}
	if view.NodeCount != 2 || view.UpdatedOKAt == nil || !view.UpdatedOKAt.Equal(okAt) || view.LastErrorAt == nil {
		t.Fatalf("refresh failure lost prior success: %+v", view)
	}
	assertSubscriptionServiceRedacted(t, err.Error(), subscriptionURL, "refresh-secret", "/feed")
	assertSubscriptionServiceRedacted(t, view.LastError, subscriptionURL, "refresh-secret", "/feed")
	got := store.subs["sub-one"]
	if got.NodeCount != 2 || got.UpdatedOKAt == nil || !got.UpdatedOKAt.Equal(okAt) || got.LastErrorAt == nil {
		t.Fatalf("stored refresh failure = %+v", got)
	}
	assertSubscriptionServiceRedacted(t, got.LastError, subscriptionURL, "refresh-secret", "/feed")
	if cached := service.subs["sub-one"]; cached.LastError != got.LastError || cached.NodeCount != 2 {
		t.Fatalf("service snapshot after refresh failure = %+v", cached)
	}
	if len(store.updateResults) != 1 {
		t.Fatalf("SaveUpdateResult calls = %d, want 1", len(store.updateResults))
	}
	saved := store.updateResults[0]
	if saved.id != "sub-one" || saved.nodeCount != 2 || !saved.okAt.IsZero() || saved.err == nil {
		t.Fatalf("saved update result = %+v", saved)
	}
	provider, providerErr := core.Provider(context.Background(), "sub-one")
	if providerErr != nil || len(provider.Nodes) != 2 || provider.Nodes[0].Name != "node-a" || provider.Nodes[1].Name != "node-b" {
		t.Fatalf("existing provider nodes changed: %+v, %v", provider, providerErr)
	}
	if len(core.appliedDesired()) != 0 {
		t.Fatal("refresh failure unexpectedly applied a new core configuration")
	}
}

func TestSubscriptionServiceCreateFromNode(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		store := newSubscriptionServiceStore()
		store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "机场", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
		core := newSubscriptionServiceCore()
		core.providers["sub-one"] = ProviderInfo{Nodes: []ProviderNode{{Name: "node-a"}, {Name: "node-b"}}}
		service := newSubscriptionServiceForTest(t, store, core)

		created, err := service.CreateFromNode(context.Background(), Profile{
			Name: "  saved node  ", Kind: KindFixed, SubscriptionID: "sub-one", NodeName: "node-a",
		})
		if err != nil {
			t.Fatal(err)
		}
		if created.ID == "" || created.Name != "saved node" || created.Kind != KindSubscription || created.SubscriptionID != "sub-one" || created.NodeName != "node-a" {
			t.Fatalf("created profile view = %+v", created)
		}
		if created.SubscriptionName != "机场" || created.Summary != "机场 · node-a" || created.Status != StatusUntested {
			t.Fatalf("decorated profile view = %+v", created)
		}
		stored, ok := store.profiles[created.ID]
		if !ok || stored.Kind != KindSubscription || stored.ListenPort != 18000 {
			t.Fatalf("stored profile = %+v, ok=%v", stored, ok)
		}
		cached, ok := service.Profile(created.ID)
		if !ok || cached.NodeName != "node-a" {
			t.Fatalf("snapshot profile = %+v, ok=%v", cached, ok)
		}
		applies := core.appliedDesired()
		if len(applies) != 1 || len(applies[0].Profiles) != 1 || applies[0].Profiles[0].ID != created.ID || applies[0].Profiles[0].NodeName != "node-a" {
			t.Fatalf("Apply Desired = %+v", applies)
		}
	})

	t.Run("duplicate node is conflict", func(t *testing.T) {
		existing := Profile{ID: "px-existing", Name: "existing node", Kind: KindSubscription, SubscriptionID: "sub-one", NodeName: "node-a", ListenPort: 18000}
		store := newSubscriptionServiceStore(existing)
		store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "subscription", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
		core := newSubscriptionServiceCore()
		core.providers["sub-one"] = ProviderInfo{Nodes: []ProviderNode{{Name: "node-a"}}}
		service := newSubscriptionServiceForTest(t, store, core)

		_, err := service.CreateFromNode(context.Background(), Profile{Name: "another name", SubscriptionID: "sub-one", NodeName: "node-a"})
		// apperr.AlreadyExists is the service-level error mapped to HTTP 409.
		if !apperr.Is(err, apperr.AlreadyExists) || !strings.Contains(err.Error(), existing.ID) || !strings.Contains(err.Error(), existing.Name) {
			t.Fatalf("duplicate node error = %v, want 409/already_exists with existing profile", err)
		}
		if len(store.profiles) != 1 || len(core.appliedDesired()) != 0 {
			t.Fatalf("duplicate create changed state: profiles=%+v applies=%+v", store.profiles, core.appliedDesired())
		}
	})

	t.Run("missing node", func(t *testing.T) {
		store := newSubscriptionServiceStore()
		store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "subscription", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
		core := newSubscriptionServiceCore()
		core.providers["sub-one"] = ProviderInfo{Nodes: []ProviderNode{{Name: "node-a"}}}
		service := newSubscriptionServiceForTest(t, store, core)

		_, err := service.CreateFromNode(context.Background(), Profile{Name: "missing", SubscriptionID: "sub-one", NodeName: "node-gone"})
		if !apperr.Is(err, apperr.InvalidRequest) || !strings.Contains(err.Error(), "node_name: 节点不存在或已失效") {
			t.Fatalf("missing node error = %v", err)
		}
		if len(store.profiles) != 0 || len(core.appliedDesired()) != 0 {
			t.Fatalf("missing node changed state: profiles=%+v applies=%+v", store.profiles, core.appliedDesired())
		}
	})

	t.Run("apply failure rolls back profile and core", func(t *testing.T) {
		store := newSubscriptionServiceStore()
		store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "subscription", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
		core := newSubscriptionServiceCore()
		core.providers["sub-one"] = ProviderInfo{Nodes: []ProviderNode{{Name: "node-a"}}}
		core.applyErrs = []error{errors.New("配置应用失败"), nil}
		service := newSubscriptionServiceForTest(t, store, core)

		_, err := service.CreateFromNode(context.Background(), Profile{Name: "saved node", SubscriptionID: "sub-one", NodeName: "node-a"})
		if !apperr.Is(err, apperr.EgressUnavailable) {
			t.Fatalf("CreateFromNode error = %v, want egress_unavailable", err)
		}
		if len(store.profiles) != 0 {
			t.Fatalf("created profile remained after rollback: %+v", store.profiles)
		}
		applies := core.appliedDesired()
		if len(applies) != 2 || len(applies[0].Profiles) != 1 || len(applies[1].Profiles) != 0 {
			t.Fatalf("Apply sequence = %+v, want create then empty rollback", applies)
		}
		createdID := applies[0].Profiles[0].ID
		if _, ok := service.Profile(createdID); ok {
			t.Fatalf("rolled back profile %q remained in service snapshot", createdID)
		}
	})
}

func TestSubscriptionServiceUpdateNodeProfile(t *testing.T) {
	existing := Profile{
		ID: "px-node", Name: "before", Kind: KindSubscription, SubscriptionID: "sub-one",
		NodeName: "node-a", ListenPort: 18001, LastTest: &TestResult{At: time.Now().UTC(), OK: true},
	}
	store := newSubscriptionServiceStore(existing)
	store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "subscription", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
	core := newSubscriptionServiceCore()
	core.providers["sub-one"] = ProviderInfo{Nodes: []ProviderNode{{Name: "node-a"}, {Name: "node-b"}}}
	service := newSubscriptionServiceForTest(t, store, core)

	updated, err := service.UpdateNodeProfile(context.Background(), existing.ID, NodeProfilePatch{
		Name: "  after  ", SubscriptionID: "sub-one", NodeName: "node-b",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "after" || updated.NodeName != "node-b" || updated.SubscriptionID != "sub-one" || updated.Status != StatusReady {
		t.Fatalf("updated view = %+v", updated)
	}
	stored := store.profiles[existing.ID]
	if stored.Name != "after" || stored.NodeName != "node-b" || stored.SubscriptionID != "sub-one" || stored.ListenPort != 18001 {
		t.Fatalf("stored updated profile = %+v", stored)
	}
	if cached, _ := service.Profile(existing.ID); cached.NodeName != "node-b" {
		t.Fatalf("snapshot was not updated: %+v", cached)
	}
	applies := core.appliedDesired()
	if len(applies) != 1 || len(applies[0].Profiles) != 1 || applies[0].Profiles[0].NodeName != "node-b" {
		t.Fatalf("Apply Desired after node change = %+v", applies)
	}

	_, err = service.UpdateNodeProfile(context.Background(), existing.ID, NodeProfilePatch{
		Name: "after", SubscriptionID: "sub-other", NodeName: "node-a",
	})
	if !apperr.Is(err, apperr.InvalidRequest) || !strings.Contains(err.Error(), "subscription_id: 所属订阅不可修改") {
		t.Fatalf("subscription mutation error = %v", err)
	}
	if got := store.profiles[existing.ID]; got.SubscriptionID != "sub-one" || got.NodeName != "node-b" {
		t.Fatalf("forbidden patch changed stored profile: %+v", got)
	}
	if len(core.appliedDesired()) != 1 {
		t.Fatal("forbidden subscription mutation applied core configuration")
	}
}

func TestSubscriptionServiceDeleteProfileAppliesRemainingDesired(t *testing.T) {
	first := Profile{ID: "px-a", Name: "a", Kind: KindSubscription, SubscriptionID: "sub-one", NodeName: "node-a", ListenPort: 18000}
	second := Profile{ID: "px-b", Name: "b", Kind: KindSubscription, SubscriptionID: "sub-one", NodeName: "node-b", ListenPort: 18001}
	store := newSubscriptionServiceStore(first, second)
	store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "subscription", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
	core := newSubscriptionServiceCore()
	core.providers["sub-one"] = ProviderInfo{Nodes: []ProviderNode{{Name: "node-a"}, {Name: "node-b"}}}
	service := newSubscriptionServiceForTest(t, store, core)

	if err := service.DeleteProfile(context.Background(), first.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.profiles[first.ID]; ok {
		t.Fatal("deleted profile remained in store")
	}
	if _, ok := service.Profile(first.ID); ok {
		t.Fatal("deleted profile remained in service snapshot")
	}
	if _, ok := service.Profile(second.ID); !ok {
		t.Fatal("remaining profile disappeared from service snapshot")
	}
	applies := core.appliedDesired()
	if len(applies) != 1 || len(applies[0].Subscriptions) != 1 || len(applies[0].Profiles) != 1 || applies[0].Profiles[0].ID != second.ID {
		t.Fatalf("Apply Desired after profile deletion = %+v", applies)
	}
}

func TestSubscriptionServiceDeleteSubscription(t *testing.T) {
	t.Run("references prevent deletion", func(t *testing.T) {
		store := newSubscriptionServiceStore()
		store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "subscription", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
		store.subRefs["sub-one"] = []string{"profile-a", "profile-b"}
		core := newSubscriptionServiceCore()
		service := newSubscriptionServiceForTest(t, store, core)

		err := service.DeleteSubscription(context.Background(), "sub-one")
		var domain *apperr.Error
		if !apperr.Is(err, apperr.InUse) || !errors.As(err, &domain) || len(domain.Refs) != 2 || domain.Refs[0] != "profile-a" || domain.Refs[1] != "profile-b" {
			t.Fatalf("DeleteSubscription error = %#v", err)
		}
		if _, ok := store.subs["sub-one"]; !ok || len(core.appliedDesired()) != 0 {
			t.Fatalf("referenced subscription was deleted: store=%+v applies=%+v", store.subs, core.appliedDesired())
		}
	})

	t.Run("last subscription disables core through empty desired", func(t *testing.T) {
		store := newSubscriptionServiceStore()
		store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "subscription", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
		core := newSubscriptionServiceCore()
		service := newSubscriptionServiceForTest(t, store, core)

		if err := service.DeleteSubscription(context.Background(), "sub-one"); err != nil {
			t.Fatal(err)
		}
		if len(store.subs) != 0 {
			t.Fatalf("subscription remained in store: %+v", store.subs)
		}
		if _, ok := service.subs["sub-one"]; ok {
			t.Fatal("subscription remained in service snapshot")
		}
		applies := core.appliedDesired()
		if len(applies) != 1 || len(applies[0].Subscriptions) != 0 || len(applies[0].Profiles) != 0 {
			t.Fatalf("last delete Apply Desired = %+v, want empty", applies)
		}
		if got := service.Status().State; got != CoreDisabled {
			t.Fatalf("core state after last subscription deletion = %q, want disabled", got)
		}
	})
}

func TestSubscriptionServiceNodesSearchTypeAndAdded(t *testing.T) {
	latency := 123
	added := Profile{ID: "px-added", Name: "added", Kind: KindSubscription, SubscriptionID: "sub-one", NodeName: "Hong Kong 01", ListenPort: 18000}
	otherSubscription := Profile{ID: "px-other", Name: "other", Kind: KindSubscription, SubscriptionID: "sub-other", NodeName: "Hong Kong 01", ListenPort: 18001}
	store := newSubscriptionServiceStore(added, otherSubscription)
	store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "one", URL: "https://one.example.com/feed", IntervalMinutes: 30}
	store.subs["sub-other"] = Subscription{ID: "sub-other", Name: "other", URL: "https://other.example.com/feed", IntervalMinutes: 30}
	core := newSubscriptionServiceCore()
	core.providers["sub-one"] = ProviderInfo{Nodes: []ProviderNode{
		{Name: "Hong Kong 01", Type: "Shadowsocks", LatencyMS: &latency},
		{Name: "hong kong 02", Type: "VMess", Timeout: true},
		{Name: "Tokyo 01", Type: "Shadowsocks"},
	}}
	service := newSubscriptionServiceForTest(t, store, core)

	searched, err := service.Nodes(context.Background(), "sub-one", "  HONG KONG  ", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(searched) != 2 || searched[0].Name != "Hong Kong 01" || searched[1].Name != "hong kong 02" {
		t.Fatalf("search results = %+v", searched)
	}
	if !searched[0].Added || searched[0].ProfileID != added.ID || searched[0].LatencyMS == nil || *searched[0].LatencyMS != latency {
		t.Fatalf("added node view = %+v", searched[0])
	}
	if searched[1].Added || searched[1].ProfileID != "" || !searched[1].Timeout {
		t.Fatalf("unadded node view = %+v", searched[1])
	}

	filtered, err := service.Nodes(context.Background(), "sub-one", "", "  SHADOWSOCKS  ")
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 2 || filtered[0].Name != "Hong Kong 01" || filtered[1].Name != "Tokyo 01" {
		t.Fatalf("protocol filter results = %+v", filtered)
	}
	combined, err := service.Nodes(context.Background(), "sub-one", "hong", "vmess")
	if err != nil || len(combined) != 1 || combined[0].Name != "hong kong 02" || combined[0].Added {
		t.Fatalf("combined filter results = %+v, %v", combined, err)
	}
}

func TestSubscriptionServiceDelayLimitsConcurrencyToEight(t *testing.T) {
	const nodeCount = 20
	store := newSubscriptionServiceStore()
	store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "subscription", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
	core := newSubscriptionServiceCore()
	provider := ProviderInfo{}
	names := make([]string, 0, nodeCount)
	for i := 0; i < nodeCount; i++ {
		name := fmt.Sprintf("node-%02d", i)
		names = append(names, name)
		provider.Nodes = append(provider.Nodes, ProviderNode{Name: name})
	}
	core.providers["sub-one"] = provider
	service := newSubscriptionServiceForTest(t, store, core)

	started := make(chan string, nodeCount)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	core.delayHook = func(_ context.Context, _, name, _ string, _ time.Duration) (int, error) {
		started <- name
		<-release
		return 25, nil
	}
	type delayResponse struct {
		results map[string]DelayResult
		err     error
	}
	done := make(chan delayResponse, 1)
	go func() {
		results, err := service.Delay(context.Background(), "sub-one", names)
		done <- delayResponse{results: results, err: err}
	}()

	for i := 0; i < 8; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d delay calls started; want 8", i)
		}
	}
	select {
	case name := <-started:
		t.Fatalf("ninth delay call %q started before a slot was released", name)
	case <-time.After(100 * time.Millisecond):
	}
	releaseAll()

	var response delayResponse
	select {
	case response = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Delay did not finish after releasing calls")
	}
	if response.err != nil || len(response.results) != nodeCount {
		t.Fatalf("Delay results = %+v, %v", response.results, response.err)
	}
	for _, name := range names {
		result := response.results[name]
		if result.LatencyMS == nil || *result.LatencyMS != 25 || result.Timeout || result.Error != "" {
			t.Errorf("Delay result for %s = %+v", name, result)
		}
	}
	calls, maxActive := core.delayStats()
	if maxActive != 8 || len(calls) != nodeCount {
		t.Fatalf("delay calls = %d, max concurrent = %d; want %d and 8", len(calls), maxActive, nodeCount)
	}
	for _, call := range calls {
		if call.testURL != "https://delay.test/probe" || call.timeout != 5*time.Second || call.subscriptionID != "sub-one" || strings.HasPrefix(call.name, "sub-one|") {
			t.Errorf("delay core call = %+v", call)
		}
	}
}

func TestSubscriptionServiceDelayUnknownTimeoutAndErrorRedaction(t *testing.T) {
	store := newSubscriptionServiceStore()
	store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "subscription", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
	core := newSubscriptionServiceCore()
	core.providers["sub-one"] = ProviderInfo{Nodes: []ProviderNode{{Name: "good"}, {Name: "timeout"}, {Name: "failed"}}}
	service := newSubscriptionServiceForTest(t, store, core)
	failure := errors.New("探测失败: https://user:delay-secret@example.com/probe")
	core.delayHook = func(_ context.Context, _, name, _ string, _ time.Duration) (int, error) {
		switch name {
		case "timeout":
			return 0, fmt.Errorf("节点测速超时: %w", context.DeadlineExceeded)
		case "failed":
			return 0, failure
		default:
			return 31, nil
		}
	}

	results, err := service.Delay(context.Background(), "sub-one", []string{"good", "timeout", "failed", "missing", "failed"})
	if err != nil || len(results) != 4 {
		t.Fatalf("Delay results = %+v, %v", results, err)
	}
	if got := results["good"]; got.LatencyMS == nil || *got.LatencyMS != 31 || got.Timeout || got.Error != "" {
		t.Errorf("successful delay = %+v", got)
	}
	if got := results["timeout"]; !got.Timeout || got.LatencyMS != nil || !strings.Contains(got.Error, "节点测速超时") {
		t.Errorf("timeout delay = %+v", got)
	}
	if got := results["failed"]; !got.Timeout || got.LatencyMS != nil || got.Error != RedactError(failure) {
		t.Errorf("failed delay = %+v, want redacted %q", got, RedactError(failure))
	} else {
		assertSubscriptionServiceRedacted(t, got.Error, "delay-secret", "user:delay-secret")
	}
	if got := results["missing"]; !got.Timeout || got.LatencyMS != nil || got.Error != "节点不存在或已失效" {
		t.Errorf("unknown node delay = %+v", got)
	}
	calls, _ := core.delayStats()
	if len(calls) != 3 {
		t.Fatalf("core Delay calls = %d, want 3 (unknown and duplicate skipped)", len(calls))
	}
	for _, call := range calls {
		if call.name == "missing" {
			t.Fatal("unknown node reached core Delay")
		}
	}
}

func TestSubscriptionServiceProfileStatusWhenNodeDisappears(t *testing.T) {
	profile := Profile{
		ID: "px-node", Name: "node", Kind: KindSubscription, SubscriptionID: "sub-one", NodeName: "node-a", ListenPort: 18000,
		LastTest: &TestResult{At: time.Now().UTC(), OK: true},
	}
	store := newSubscriptionServiceStore(profile)
	store.subs["sub-one"] = Subscription{ID: "sub-one", Name: "subscription", URL: "https://sub.example.com/feed", IntervalMinutes: 30}
	core := newSubscriptionServiceCore()
	core.providers["sub-one"] = ProviderInfo{Nodes: []ProviderNode{{Name: "node-a"}}}
	service := newSubscriptionServiceForTest(t, store, core)

	before, err := service.GetProfileView(context.Background(), profile.ID)
	if err != nil || before.Status != StatusReady {
		t.Fatalf("profile before node disappearance = %+v, %v", before, err)
	}
	core.setProvider("sub-one", ProviderInfo{Nodes: []ProviderNode{{Name: "node-b"}}})
	after, err := service.GetProfileView(context.Background(), profile.ID)
	if err != nil || after.Status != StatusNodeMissing {
		t.Fatalf("profile after node disappearance = %+v, %v; want node_missing", after, err)
	}
}

func newSubscriptionServiceForTest(t *testing.T, store *subscriptionServiceStore, core *subscriptionServiceCore) *Service {
	t.Helper()
	pool := NewPool(nil)
	service, err := NewService(context.Background(), store, pool, "https://delay.test/probe", core)
	if err != nil {
		pool.Close()
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return service
}

func subscriptionServiceStringPtr(value string) *string { return &value }

func assertSubscriptionServiceRedacted(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if secret != "" && strings.Contains(text, secret) {
			t.Errorf("error text leaked %q: %q", secret, text)
		}
	}
	if !strings.Contains(text, "***") {
		t.Errorf("error text has no redaction marker: %q", text)
	}
}

type subscriptionServiceUpdateResult struct {
	id        string
	nodeCount int
	okAt      time.Time
	err       error
}

type subscriptionServiceStore struct {
	*serviceStore
	mu            sync.Mutex
	subRefs       map[string][]string
	updateResults []subscriptionServiceUpdateResult
	nextSubID     int
	nextProfileID int
}

func newSubscriptionServiceStore(profiles ...Profile) *subscriptionServiceStore {
	return &subscriptionServiceStore{
		serviceStore: newServiceStore(profiles...),
		subRefs:      map[string][]string{},
	}
}

func (s *subscriptionServiceStore) GetSubscription(_ context.Context, id string) (Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	subscription, ok := s.subs[id]
	if !ok {
		return Subscription{}, apperr.New(apperr.NotFound, "subscription not found")
	}
	return subscription, nil
}

func (s *subscriptionServiceStore) CreateSubscription(_ context.Context, subscription Subscription) (Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.subs {
		if existing.Name == subscription.Name {
			return Subscription{}, apperr.New(apperr.AlreadyExists, "duplicate subscription")
		}
	}
	if subscription.ID == "" {
		s.nextSubID++
		subscription.ID = fmt.Sprintf("sub-created-%d", s.nextSubID)
	}
	now := time.Now().UTC()
	subscription.CreatedAt = now
	subscription.UpdatedAt = now
	s.subs[subscription.ID] = subscription
	return subscription, nil
}

func (s *subscriptionServiceStore) UpdateSubscription(_ context.Context, subscription Subscription) (Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.subs[subscription.ID]
	if !ok {
		return Subscription{}, apperr.New(apperr.NotFound, "subscription not found")
	}
	subscription.NodeCount = existing.NodeCount
	subscription.UpdatedOKAt = existing.UpdatedOKAt
	subscription.LastError = existing.LastError
	subscription.LastErrorAt = existing.LastErrorAt
	subscription.CreatedAt = existing.CreatedAt
	subscription.UpdatedAt = time.Now().UTC()
	s.subs[subscription.ID] = subscription
	return subscription, nil
}

func (s *subscriptionServiceStore) DeleteSubscription(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.subs[id]; !ok {
		return apperr.New(apperr.NotFound, "subscription not found")
	}
	delete(s.subs, id)
	return nil
}

func (s *subscriptionServiceStore) SubscriptionRefs(_ context.Context, id string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.subRefs[id]...), nil
}

func (s *subscriptionServiceStore) SaveUpdateResult(_ context.Context, id string, nodeCount int, okAt time.Time, updateErr error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	subscription, ok := s.subs[id]
	if !ok {
		return apperr.New(apperr.NotFound, "subscription not found")
	}
	s.updateResults = append(s.updateResults, subscriptionServiceUpdateResult{id: id, nodeCount: nodeCount, okAt: okAt, err: updateErr})
	if updateErr != nil {
		now := time.Now().UTC()
		subscription.LastError = RedactError(updateErr, subscription.URL)
		subscription.LastErrorAt = &now
	} else {
		if okAt.IsZero() {
			okAt = time.Now().UTC()
		}
		subscription.NodeCount = nodeCount
		subscription.UpdatedOKAt = &okAt
		subscription.LastError = ""
		subscription.LastErrorAt = nil
	}
	s.subs[id] = subscription
	return nil
}

func (s *subscriptionServiceStore) CreateSubscriptionProfile(_ context.Context, profile Profile, minPort, maxPort int) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.subs[profile.SubscriptionID]; !ok {
		return Profile{}, apperr.New(apperr.InvalidRequest, "subscription_id: 订阅不存在")
	}
	usedPorts := map[int]bool{}
	for _, existing := range s.profiles {
		usedPorts[existing.ListenPort] = true
		if existing.Kind == KindSubscription && existing.SubscriptionID == profile.SubscriptionID && existing.NodeName == profile.NodeName {
			return Profile{}, apperr.New(apperr.AlreadyExists, fmt.Sprintf("节点已保存为代理 %s (%s)", existing.ID, existing.Name))
		}
		if existing.Name == profile.Name {
			return Profile{}, apperr.New(apperr.AlreadyExists, "duplicate profile name")
		}
	}
	port := 0
	for candidate := minPort; candidate <= maxPort; candidate++ {
		if !usedPorts[candidate] {
			port = candidate
			break
		}
	}
	if port == 0 {
		return Profile{}, apperr.New(apperr.InvalidRequest, "listen_port: 端口区间已耗尽")
	}
	if profile.ID == "" {
		s.nextProfileID++
		profile.ID = fmt.Sprintf("px-created-%d", s.nextProfileID)
	}
	now := time.Now().UTC()
	profile.CreatedAt = now
	profile.UpdatedAt = now
	profile.ListenPort = port
	s.profiles[profile.ID] = cloneProfile(profile)
	return cloneProfile(profile), nil
}

type subscriptionServiceDelayCall struct {
	subscriptionID string
	name           string
	testURL        string
	timeout        time.Duration
}

type subscriptionServiceCore struct {
	mu sync.Mutex

	status       CoreStatus
	providers    map[string]ProviderInfo
	providerErr  error
	refreshErr   error
	applyErrs    []error
	applies      []Desired
	providerCall []string
	refreshCalls int

	delayHook   func(context.Context, string, string, string, time.Duration) (int, error)
	delayCalls  []subscriptionServiceDelayCall
	delayActive int
	delayMax    int
}

func newSubscriptionServiceCore() *subscriptionServiceCore {
	return &subscriptionServiceCore{
		status:    CoreStatus{State: CoreReady},
		providers: map[string]ProviderInfo{},
	}
}

func (c *subscriptionServiceCore) Status() CoreStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *subscriptionServiceCore) NodeState(subID, node string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status.State != CoreReady {
		return errors.New("核心未就绪")
	}
	provider, ok := c.providers[subID]
	if !ok {
		return errors.New("订阅不在核心快照中")
	}
	for _, candidate := range provider.Nodes {
		if candidate.Name == node {
			return nil
		}
	}
	return errors.New("节点已失效")
}

func (c *subscriptionServiceCore) Apply(_ context.Context, desired Desired) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.applies = append(c.applies, cloneDesired(desired))
	var err error
	if len(c.applyErrs) > 0 {
		err = c.applyErrs[0]
		c.applyErrs = c.applyErrs[1:]
	}
	if err == nil {
		if len(desired.Subscriptions) == 0 {
			c.status = CoreStatus{State: CoreDisabled}
		} else {
			c.status = CoreStatus{State: CoreReady}
		}
	}
	return err
}

func (c *subscriptionServiceCore) Provider(_ context.Context, subID string) (ProviderInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.providerCall = append(c.providerCall, subID)
	if c.providerErr != nil {
		return ProviderInfo{}, c.providerErr
	}
	provider, ok := c.providers[subID]
	if !ok {
		return ProviderInfo{}, errors.New("provider not found")
	}
	return cloneSubscriptionServiceProvider(provider), nil
}

func (c *subscriptionServiceCore) RefreshProvider(_ context.Context, subID string) (ProviderInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshCalls++
	if c.refreshErr != nil {
		return ProviderInfo{}, c.refreshErr
	}
	provider, ok := c.providers[subID]
	if !ok {
		return ProviderInfo{}, errors.New("provider not found")
	}
	return cloneSubscriptionServiceProvider(provider), nil
}

func (c *subscriptionServiceCore) Delay(ctx context.Context, subscriptionID, name, testURL string, timeout time.Duration) (int, error) {
	c.mu.Lock()
	c.delayCalls = append(c.delayCalls, subscriptionServiceDelayCall{subscriptionID: subscriptionID, name: name, testURL: testURL, timeout: timeout})
	c.delayActive++
	if c.delayActive > c.delayMax {
		c.delayMax = c.delayActive
	}
	hook := c.delayHook
	c.mu.Unlock()

	latency, err := 0, error(nil)
	if hook != nil {
		latency, err = hook(ctx, subscriptionID, name, testURL, timeout)
	}

	c.mu.Lock()
	c.delayActive--
	c.mu.Unlock()
	return latency, err
}

func (c *subscriptionServiceCore) PortRange() (int, int) { return 18000, 18020 }

func (c *subscriptionServiceCore) appliedDesired() []Desired {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Desired, 0, len(c.applies))
	for _, desired := range c.applies {
		out = append(out, cloneDesired(desired))
	}
	return out
}

func (c *subscriptionServiceCore) providerCallCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.providerCall)
}

func (c *subscriptionServiceCore) delayStats() ([]subscriptionServiceDelayCall, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]subscriptionServiceDelayCall(nil), c.delayCalls...), c.delayMax
}

func (c *subscriptionServiceCore) setProvider(subID string, provider ProviderInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.providers[subID] = cloneSubscriptionServiceProvider(provider)
}

func cloneSubscriptionServiceProvider(provider ProviderInfo) ProviderInfo {
	provider.Nodes = append([]ProviderNode(nil), provider.Nodes...)
	for i := range provider.Nodes {
		provider.Nodes[i].LatencyMS = cloneInt(provider.Nodes[i].LatencyMS)
	}
	return provider
}
