package egress

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/account"
	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/credential"
	"github.com/aceaura/model-surge-upstream/backend/internal/egresstest"
	"github.com/aceaura/model-surge-upstream/backend/model"
	"github.com/aceaura/model-surge-upstream/backend/proxyplane"
	"github.com/aceaura/model-surge-upstream/backend/resolve"
	"gopkg.in/yaml.v3"
)

const (
	integrationSubscriptionID = "sub_integration"
	integrationProfileA       = "px_a"
	integrationProfileB       = "px_b"
	integrationNodeA          = "node-a"
	integrationNodeB          = "node-b"
)

// These tests execute the real Linux Mihomo binary. The recording proxies,
// subscription server, upstream, test process and Mihomo must all share one
// network namespace because every test listener is deliberately loopback-only.
func TestMihomoIntegrationConcurrentCONNECTsStayOnAssignedSOCKS5Nodes(t *testing.T) {
	fixture := newMihomoIntegrationFixture(t)

	const requestsPerProfile = 8
	type result struct {
		profile string
		err     error
	}
	results := make(chan result, requestsPerProfile*2)
	var wg sync.WaitGroup
	for _, profile := range fixture.desired.Profiles {
		profile := profile
		for i := 0; i < requestsPerProfile; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				client := fixture.client(profile, false)
				path := fmt.Sprintf("/%s/%d", profile.ID, i)
				err := integrationGET(client, fixture.upstream.URL()+path)
				results <- result{profile: profile.ID, err: err}
			}(i)
		}
	}
	wg.Wait()
	close(results)
	for result := range results {
		if result.err != nil {
			t.Errorf("%s request: %v", result.profile, result.err)
		}
	}
	if t.Failed() {
		return
	}

	integrationAssertOnlyTarget(t, fixture.proxyA, fixture.upstream.Addr(), requestsPerProfile)
	integrationAssertOnlyTarget(t, fixture.proxyB, fixture.upstream.Addr(), requestsPerProfile)
	if got := fixture.upstream.Count(); got != requestsPerProfile*2 {
		t.Fatalf("upstream request count = %d, want %d", got, requestsPerProfile*2)
	}
	for _, profile := range fixture.desired.Profiles {
		if got := fixture.upstream.PathCount("/" + profile.ID + "/"); got != requestsPerProfile {
			t.Errorf("upstream paths for %s = %d, want %d; paths=%v", profile.ID, got, requestsPerProfile, fixture.upstream.Paths())
		}
	}

	delayRequests := make(chan struct{}, 4)
	delayUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		delayRequests <- struct{}{}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer delayUpstream.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	delay, err := fixture.core.Delay(ctx, integrationSubscriptionID, integrationNodeA, delayUpstream.URL+"/provider-delay", 5*time.Second)
	cancel()
	if err != nil || delay <= 0 {
		t.Fatalf("provider node delay = %d, %v", delay, err)
	}
	if got := len(delayRequests); got != 1 {
		t.Fatalf("provider delay upstream requests = %d, want 1", got)
	}
}

func TestMihomoIntegrationResolvedAccountsStayOnAssignedNodes(t *testing.T) {
	fixture := newMihomoIntegrationFixture(t)
	accounts := integrationAccounts{data: map[string]account.Account{}}
	models := integrationModels{data: map[string]model.Model{}}
	for _, item := range []struct {
		accountName string
		modelID     string
		profileID   string
	}{
		{accountName: "account-a", modelID: "account-a/model", profileID: integrationProfileA},
		{accountName: "account-b", modelID: "account-b/model", profileID: integrationProfileB},
	} {
		accounts.data[item.accountName] = account.Account{
			Name: item.accountName, ProviderID: "openai.global.api.standard",
			Credential: credential.Credential{Kind: "api_key", APIKey: "sk-upstream-test"},
			BaseURL:    fixture.upstream.URL(), ProxyID: item.profileID, Enabled: true,
		}
		models.data[item.modelID] = model.Model{
			ID: item.modelID, Account: item.accountName, NativeModel: "upstream-model",
			Protocol: "chat_completions", Enabled: true,
		}
	}
	resolver := resolve.NewResolver(accounts, models)
	handler := proxyplane.NewHandler("integration-client-key", resolver, nil).WithEgress(integrationAccountEgress{fixture: fixture})

	const requestsPerAccount = 6
	results := make(chan error, requestsPerAccount*2)
	var wg sync.WaitGroup
	for _, modelID := range []string{"account-a/model", "account-b/model"} {
		for i := 0; i < requestsPerAccount; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"ping"}]}`, modelID)
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer integration-client-key")
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					results <- fmt.Errorf("%s returned HTTP %d: %s", modelID, rec.Code, rec.Body.String())
					return
				}
				results <- nil
			}()
		}
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Error(err)
		}
	}
	if t.Failed() {
		return
	}
	integrationAssertOnlyTarget(t, fixture.proxyA, fixture.upstream.Addr(), requestsPerAccount)
	integrationAssertOnlyTarget(t, fixture.proxyB, fixture.upstream.Addr(), requestsPerAccount)
	if got := fixture.upstream.Count(); got != requestsPerAccount*2 {
		t.Fatalf("resolved account upstream requests = %d, want %d", got, requestsPerAccount*2)
	}
}

type integrationAccounts struct {
	data map[string]account.Account
}

func (s integrationAccounts) Get(_ context.Context, name string) (account.Account, error) {
	acc, ok := s.data[name]
	if !ok {
		return account.Account{}, apperr.New(apperr.NotFound, "account not found")
	}
	return acc, nil
}

type integrationModels struct {
	data map[string]model.Model
}

func (s integrationModels) Get(_ context.Context, id string) (model.Model, error) {
	m, ok := s.data[id]
	if !ok {
		return model.Model{}, apperr.New(apperr.NotFound, "model not found")
	}
	return m, nil
}

func (s integrationModels) List(_ context.Context, accountName string) ([]model.Model, error) {
	out := []model.Model{}
	for _, m := range s.data {
		if accountName == "" || m.Account == accountName {
			out = append(out, m)
		}
	}
	return out, nil
}

type integrationAccountEgress struct {
	fixture *mihomoIntegrationFixture
}

func (a integrationAccountEgress) RoundTripper(proxyID string) (http.RoundTripper, error) {
	for _, profile := range a.fixture.desired.Profiles {
		if profile.ID != proxyID {
			continue
		}
		return &guardedTransport{
			base: a.fixture.baseTransport(profile, false), profile: profile,
			state: func(p Profile) error { return a.fixture.core.NodeState(p.SubscriptionID, p.NodeName) },
		}, nil
	}
	return nil, apperr.New(apperr.EgressUnavailable, "unknown integration egress")
}

func TestMihomoIntegrationApplyOtherProfilePreservesInflightTransport(t *testing.T) {
	fixture := newMihomoIntegrationFixture(t)
	profileA := fixture.desired.Profiles[0]
	clientA := fixture.client(profileA, true)

	arrived, release := fixture.upstream.Block("/inflight")
	type response struct{ err error }
	responseCh := make(chan response, 1)
	go func() {
		responseCh <- response{err: integrationGET(clientA, fixture.upstream.URL()+"/inflight")}
	}()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight CONNECT request did not reach upstream")
	}

	changed := integrationCloneDesired(fixture.desired)
	changed.Profiles[1].NodeName = integrationNodeA
	fixture.apply(t, changed)
	release()
	select {
	case result := <-responseCh:
		if result.err != nil {
			t.Fatalf("in-flight request was interrupted by another profile Apply: %v", result.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight request did not finish after Apply")
	}

	// Reuse A's existing Transport after B was edited. It must retain A's
	// listener and node rather than consulting B's mutated profile.
	if err := integrationGET(clientA, fixture.upstream.URL()+"/same-a-transport"); err != nil {
		t.Fatalf("existing A transport after Apply: %v", err)
	}
	beforeB := fixture.proxyA.Count()
	if err := integrationGET(fixture.client(changed.Profiles[1], false), fixture.upstream.URL()+"/edited-b"); err != nil {
		t.Fatalf("edited B request: %v", err)
	}
	if got := fixture.proxyA.Count(); got != beforeB+1 {
		t.Fatalf("edited B did not make exactly one CONNECT through node A: before=%d after=%d records=%v", beforeB, got, fixture.proxyA.Records())
	}
	if got := fixture.proxyB.Count(); got != 0 {
		t.Fatalf("profile A or edited B leaked through node B: %+v", fixture.proxyB.Records())
	}
	for _, target := range fixture.proxyA.Targets() {
		if target != fixture.upstream.Addr() {
			t.Fatalf("unexpected node A target %q in %v", target, fixture.proxyA.Targets())
		}
	}
	if got := fixture.upstream.PathCount("/inflight"); got != 1 {
		t.Errorf("in-flight path count = %d", got)
	}
	if got := fixture.upstream.PathCount("/same-a-transport"); got != 1 {
		t.Errorf("existing transport path count = %d", got)
	}
	if got := fixture.upstream.PathCount("/edited-b"); got != 1 {
		t.Errorf("edited B path count = %d", got)
	}
}

func TestMihomoIntegrationMissingNodeFailsClosedAtGuardAndCore(t *testing.T) {
	fixture := newMihomoIntegrationFixture(t)
	profileA := fixture.desired.Profiles[0]
	if err := integrationGET(fixture.client(profileA, false), fixture.upstream.URL()+"/before-node-removal"); err != nil {
		t.Fatalf("initial request: %v", err)
	}

	fixture.subscription.Set(http.StatusOK, integrationProviderBody(integrationNode{Name: integrationNodeB, Address: fixture.proxyB.Addr()}))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := fixture.core.UpdateProvider(ctx, integrationSubscriptionID)
	cancel()
	if err != nil {
		t.Fatalf("valid provider update that removed node A: %v", err)
	}
	if err := fixture.core.NodeState(integrationSubscriptionID, integrationNodeA); err == nil {
		t.Fatal("removed node A is still present in the core snapshot")
	}
	if err := fixture.core.NodeState(integrationSubscriptionID, integrationNodeB); err != nil {
		t.Fatalf("retained node B should remain ready: %v", err)
	}
	provider, err := fixture.core.Provider(context.Background(), integrationSubscriptionID)
	if err != nil || len(provider.Nodes) != 1 || provider.Nodes[0].Name != integrationNodeB {
		t.Fatalf("provider after node removal = %+v, %v", provider, err)
	}

	proxyACount, proxyBCount := fixture.proxyA.Count(), fixture.proxyB.Count()
	upstreamCount := fixture.upstream.Count()
	err = integrationGET(fixture.client(profileA, false), fixture.upstream.URL()+"/guarded-missing-node")
	if err == nil || !apperr.Is(err, apperr.EgressUnavailable) {
		t.Fatalf("guarded missing-node request error = %v, want egress_unavailable", err)
	}
	integrationAssertNoNewTraffic(t, fixture, proxyACount, proxyBCount, upstreamCount)

	// Bypass the Go guard to prove the real core also fails closed. A DIRECT or
	// COMPATIBLE fallback would make this HTTPS CONNECT reach the upstream.
	rawClient := fixture.rawClient(profileA)
	err = integrationGET(rawClient, fixture.upstream.URL()+"/raw-missing-node")
	if err == nil {
		t.Fatal("raw CONNECT through an empty select group unexpectedly succeeded; MATCH/empty-fallback did not REJECT")
	}
	integrationAssertNoNewTraffic(t, fixture, proxyACount, proxyBCount, upstreamCount)

	active, readErr := os.ReadFile(filepath.Join(fixture.core.cfg.Dir, "active.yaml"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	var doc renderDocument
	if err := yaml.Unmarshal(active, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Rules) != 1 || doc.Rules[0] != "MATCH,REJECT" {
		t.Fatalf("active rules = %v", doc.Rules)
	}
	for _, group := range doc.ProxyGroups {
		if group.Name == integrationProfileA && group.EmptyFallback != "REJECT" {
			t.Fatalf("empty fallback for %s = %q", group.Name, group.EmptyFallback)
		}
	}
}

func TestMihomoIntegrationSubscriptionFormats(t *testing.T) {
	for _, format := range []string{"clash-yaml", "uri-list", "base64-uri-list"} {
		t.Run(format, func(t *testing.T) {
			fixture := newMihomoIntegrationFixture(t)
			if format == "clash-yaml" {
				fullConfig := integrationProviderBody(
					integrationNode{Name: integrationNodeA, Address: fixture.proxyA.Addr()},
					integrationNode{Name: integrationNodeB, Address: fixture.proxyB.Addr()},
				) + `
proxy-groups:
  - name: foreign-group
    type: select
    proxies: [DIRECT]
rules:
  - DOMAIN-SUFFIX,foreign.invalid,DIRECT
  - MATCH,DIRECT
dns:
  enable: true
  nameserver: [203.0.113.53]
tun:
  enable: true
  stack: system
`
				fixture.subscription.Set(http.StatusOK, fullConfig)
				if _, err := fixture.core.RefreshProvider(context.Background(), integrationSubscriptionID); err != nil {
					t.Fatal(err)
				}
				active, err := os.ReadFile(filepath.Join(fixture.core.cfg.Dir, "active.yaml"))
				if err != nil {
					t.Fatal(err)
				}
				for _, inherited := range []string{"foreign-group", "foreign.invalid", "203.0.113.53", "stack: system"} {
					if bytes.Contains(active, []byte(inherited)) {
						t.Errorf("active config inherited subscription section value %q", inherited)
					}
				}
				var doc renderDocument
				if err := yaml.Unmarshal(active, &doc); err != nil {
					t.Fatal(err)
				}
				if len(doc.Rules) != 1 || doc.Rules[0] != "MATCH,REJECT" {
					t.Errorf("active rules inherited subscription routing: %v", doc.Rules)
				}
			} else {
				uris := "socks5://127.0.0.1:" + strings.TrimPrefix(fixture.proxyA.Addr(), "127.0.0.1:") + "#node-a\n" +
					"socks5://127.0.0.1:" + strings.TrimPrefix(fixture.proxyB.Addr(), "127.0.0.1:") + "#node-b\n"
				if format == "base64-uri-list" {
					uris = base64.StdEncoding.EncodeToString([]byte(uris))
				}
				fixture.subscription.Set(http.StatusOK, uris)
				if _, err := fixture.core.RefreshProvider(context.Background(), integrationSubscriptionID); err != nil {
					t.Fatal(err)
				}
			}
			provider, err := fixture.core.Provider(context.Background(), integrationSubscriptionID)
			if err != nil || len(provider.Nodes) != 2 || provider.Nodes[0].Name != integrationNodeA || provider.Nodes[1].Name != integrationNodeB {
				t.Fatalf("provider nodes=%+v err=%v", provider, err)
			}
			if err := integrationGET(fixture.client(fixture.desired.Profiles[0], false), fixture.upstream.URL()+"/format-"+format); err != nil {
				t.Fatal(err)
			}
			if fixture.proxyA.Count() != 1 || fixture.proxyB.Count() != 0 {
				t.Fatalf("format routing leaked: A=%d B=%d", fixture.proxyA.Count(), fixture.proxyB.Count())
			}
		})
	}
}

func TestMihomoIntegrationProviderFailuresRetainCacheAndReturnErrors(t *testing.T) {
	fixture := newMihomoIntegrationFixture(t)
	cachePath := filepath.Join(fixture.core.cfg.Dir, "providers", integrationSubscriptionID+".yaml")
	originalCache, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("read initially populated provider cache: %v", err)
	}
	if len(originalCache) == 0 {
		t.Fatal("initial provider cache is empty")
	}

	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "HTTP 500", status: http.StatusInternalServerError, body: "upstream failed"},
		{name: "empty response", status: http.StatusOK, body: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture.subscription.Set(test.status, test.body)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := fixture.core.UpdateProvider(ctx, integrationSubscriptionID)
			cancel()
			// Service owns database persistence. At core level the update error
			// itself is the observable failure contract; do not invent a Service.
			if err == nil {
				t.Fatal("failed provider update returned no observable error")
			}
			if test.status == http.StatusInternalServerError && !strings.Contains(err.Error(), "HTTP 500") {
				t.Errorf("provider error does not retain HTTP status: %v", err)
			}

			cache, readErr := os.ReadFile(cachePath)
			if readErr != nil {
				t.Fatalf("provider cache disappeared after failed update: %v", readErr)
			}
			if !bytes.Equal(cache, originalCache) {
				t.Fatal("failed update replaced or truncated the last good provider cache")
			}
			integrationAssertPinned(t, fixture.core, fixture.desired)
			provider, providerErr := fixture.core.Provider(context.Background(), integrationSubscriptionID)
			if providerErr != nil || len(provider.Nodes) != 2 {
				t.Fatalf("last good provider nodes were not retained: %+v, %v", provider, providerErr)
			}
			beforeCONNECTs := fixture.proxyA.Count()
			if err := integrationGET(fixture.client(fixture.desired.Profiles[0], false), fixture.upstream.URL()+"/cached-"+url.PathEscape(test.name)); err != nil {
				t.Fatalf("last good cached node could not carry traffic: %v", err)
			}
			if got := fixture.proxyA.Count(); got != beforeCONNECTs+1 {
				t.Fatalf("cached request did not make exactly one CONNECT through node A: before=%d after=%d", beforeCONNECTs, got)
			}
		})
	}
}

func TestMihomoIntegrationServiceRefreshRecordsFailureAndRetainsCache(t *testing.T) {
	fixture := newMihomoIntegrationFixture(t)
	cachePath := filepath.Join(fixture.core.cfg.Dir, "providers", integrationSubscriptionID+".yaml")
	originalCache, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	store := newSubscriptionServiceStore()
	for _, subscription := range fixture.desired.Subscriptions {
		subscription.NodeCount = 2
		now := time.Now().UTC()
		subscription.UpdatedOKAt = &now
		store.subs[subscription.ID] = subscription
	}
	for _, profile := range fixture.desired.Profiles {
		store.profiles[profile.ID] = profile
	}
	pool := NewPool(nil)
	defer pool.Close()
	service, err := NewService(context.Background(), store, pool, fixture.upstream.URL(), fixture.core)
	if err != nil {
		t.Fatal(err)
	}
	lastSuccess := *store.subs[integrationSubscriptionID].UpdatedOKAt
	for i, test := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "HTTP 500", status: http.StatusInternalServerError, body: "upstream failed"},
		{name: "empty response", status: http.StatusOK, body: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture.subscription.Set(test.status, test.body)
			view, err := service.RefreshSubscription(context.Background(), integrationSubscriptionID)
			if err == nil || view.LastError == "" || view.LastErrorAt == nil || view.NodeCount != 2 ||
				view.UpdatedOKAt == nil || !view.UpdatedOKAt.Equal(lastSuccess) {
				t.Fatalf("failed refresh view=%+v err=%v", view, err)
			}
			if test.status == http.StatusInternalServerError && !strings.Contains(view.LastError, "HTTP 500") {
				t.Errorf("refresh error lost upstream status: %q", view.LastError)
			}
			if strings.Contains(view.LastError, fixture.subscription.server.URL) {
				t.Errorf("refresh error leaked subscription URL: %q", view.LastError)
			}
			cache, err := os.ReadFile(cachePath)
			if err != nil || !bytes.Equal(cache, originalCache) {
				t.Fatalf("failed service refresh changed provider cache: %v", err)
			}
			provider, err := fixture.core.Provider(context.Background(), integrationSubscriptionID)
			if err != nil || len(provider.Nodes) != 2 {
				t.Fatalf("failed refresh discarded old nodes: %+v err=%v", provider, err)
			}
			if err := integrationGET(fixture.client(fixture.desired.Profiles[0], false), fixture.upstream.URL()+fmt.Sprintf("/service-refresh-cache-%d", i)); err != nil {
				t.Fatal(err)
			}
		})
	}
	fixture.subscription.Set(http.StatusOK, integrationProviderBody(
		integrationNode{Name: integrationNodeA, Address: fixture.proxyA.Addr()},
		integrationNode{Name: integrationNodeB, Address: fixture.proxyB.Addr()},
	))
	view, err := service.RefreshSubscription(context.Background(), integrationSubscriptionID)
	if err != nil || view.LastError != "" || view.LastErrorAt != nil || view.NodeCount != 2 || view.UpdatedOKAt == nil {
		t.Fatalf("successful refresh view=%+v err=%v", view, err)
	}
	profiles, err := service.ListProfileViews(context.Background())
	if err != nil || len(profiles) != 2 || profiles[0].NodeType != "Socks5" && profiles[0].NodeType != "socks5" {
		t.Fatalf("service node types=%+v err=%v", profiles, err)
	}
}

func TestMihomoIntegrationKilledCoreGuardFailsBeforeRecovery(t *testing.T) {
	fixture := newMihomoIntegrationFixture(t)
	profileA := fixture.desired.Profiles[0]
	if err := integrationGET(fixture.client(profileA, false), fixture.upstream.URL()+"/before-kill"); err != nil {
		t.Fatalf("initial request: %v", err)
	}
	proxyACount, proxyBCount := fixture.proxyA.Count(), fixture.proxyB.Count()
	upstreamCount := fixture.upstream.Count()

	pid := integrationMihomoPID(t, fixture.core)
	process, err := os.FindProcess(pid)
	if err != nil {
		t.Fatalf("find Mihomo process %d: %v", pid, err)
	}
	if err := process.Kill(); err != nil {
		t.Fatalf("kill Mihomo process %d: %v", pid, err)
	}
	integrationWait(t, 10*time.Second, func() bool {
		status := fixture.core.Status()
		return status.State == CoreError && status.LastError != ""
	}, "core did not expose its unexpected process exit")

	// The production guardedTransport checks NodeState before any dial. While
	// the supervisor is in error/backoff, no listener or upstream may be used.
	err = integrationGET(fixture.client(profileA, false), fixture.upstream.URL()+"/during-backoff")
	if err == nil || !apperr.Is(err, apperr.EgressUnavailable) {
		t.Fatalf("request before core recovery = %v, want egress_unavailable", err)
	}
	integrationAssertNoNewTraffic(t, fixture, proxyACount, proxyBCount, upstreamCount)

	integrationWait(t, 20*time.Second, func() bool {
		return fixture.core.Status().State == CoreReady
	}, "core did not recover after backoff")
	integrationWaitPinned(t, fixture.core, fixture.desired)
	if err := integrationGET(fixture.client(profileA, false), fixture.upstream.URL()+"/after-recovery"); err != nil {
		t.Fatalf("request after backoff recovery: %v", err)
	}
	if got := fixture.upstream.Count(); got != upstreamCount+1 {
		t.Fatalf("upstream count after recovery = %d, want %d", got, upstreamCount+1)
	}
	if got := fixture.proxyA.Count(); got != proxyACount+1 {
		t.Fatalf("node A CONNECT count after recovery = %d, want %d; records=%v", got, proxyACount+1, fixture.proxyA.Records())
	}
	if got := fixture.proxyB.Count(); got != proxyBCount {
		t.Fatalf("recovery leaked traffic to node B: before=%d after=%d", proxyBCount, got)
	}
}

func TestMihomoIntegrationLoopbackOnlyAndControllerRequiresSecret(t *testing.T) {
	fixture := newMihomoIntegrationFixture(t)
	active, err := os.ReadFile(filepath.Join(fixture.core.cfg.Dir, "active.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc renderDocument
	if err := yaml.Unmarshal(active, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.AllowLAN || doc.BindAddress != "127.0.0.1" {
		t.Fatalf("unsafe global bind configuration: allow-lan=%v bind-address=%q", doc.AllowLAN, doc.BindAddress)
	}
	host, _, err := net.SplitHostPort(doc.ExternalController)
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("external-controller = %q, %v", doc.ExternalController, err)
	}

	ports := []int{fixture.core.cfg.ControllerPort}
	for _, listener := range doc.Listeners {
		if listener.Listen != "127.0.0.1" {
			t.Errorf("listener %s has non-loopback address %q", listener.Name, listener.Listen)
		}
		ports = append(ports, listener.Port)
	}
	if len(ports) != 3 {
		t.Fatalf("listener count = %d, want controller plus two profile listeners", len(ports)-1)
	}
	for _, port := range ports {
		integrationAssertProcLoopbackListener(t, port)
	}
	integrationAssertNonLoopbackCannotConnect(t, ports)

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	request, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/version", fixture.core.cfg.ControllerPort), nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("unauthenticated controller request: %v", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	_ = response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("controller without secret returned HTTP %d, want 401", response.StatusCode)
	}
}

type integrationNode struct {
	Name    string
	Address string
}

type integrationSubscription struct {
	server *httptest.Server
	mu     sync.RWMutex
	status int
	body   string
}

func newIntegrationSubscription(t *testing.T, body string) *integrationSubscription {
	t.Helper()
	subscription := &integrationSubscription{status: http.StatusOK, body: body}
	subscription.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		subscription.mu.RLock()
		status, responseBody := subscription.status, subscription.body
		subscription.mu.RUnlock()
		w.Header().Set("Content-Type", "application/yaml")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, responseBody)
	}))
	t.Cleanup(subscription.server.Close)
	return subscription
}

func (s *integrationSubscription) Set(status int, body string) {
	s.mu.Lock()
	s.status, s.body = status, body
	s.mu.Unlock()
}

func integrationProviderBody(nodes ...integrationNode) string {
	var body strings.Builder
	body.WriteString("proxies:\n")
	for _, node := range nodes {
		_, portText, err := net.SplitHostPort(node.Address)
		if err != nil {
			panic(err)
		}
		port, err := strconv.Atoi(portText)
		if err != nil {
			panic(err)
		}
		fmt.Fprintf(&body, "  - name: %s\n    type: socks5\n    server: 127.0.0.1\n    port: %d\n    udp: false\n", node.Name, port)
	}
	return body.String()
}

type integrationUpstream struct {
	server *httptest.Server

	mu        sync.Mutex
	paths     []string
	blockPath string
	arrived   chan struct{}
	release   chan struct{}
	blockOnce *sync.Once
}

func newIntegrationUpstream(t *testing.T) *integrationUpstream {
	t.Helper()
	upstream := &integrationUpstream{}
	upstream.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.mu.Lock()
		upstream.paths = append(upstream.paths, r.URL.RequestURI())
		blocked := r.URL.RequestURI() == upstream.blockPath
		arrived, release, once := upstream.arrived, upstream.release, upstream.blockOnce
		upstream.mu.Unlock()
		if blocked {
			once.Do(func() { close(arrived) })
			<-release
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(upstream.server.Close)
	t.Cleanup(upstream.Unblock)
	return upstream
}

func (u *integrationUpstream) URL() string  { return u.server.URL }
func (u *integrationUpstream) Addr() string { return u.server.Listener.Addr().String() }

func (u *integrationUpstream) Count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.paths)
}

func (u *integrationUpstream) Paths() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.paths...)
}

func (u *integrationUpstream) PathCount(prefix string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	count := 0
	for _, path := range u.paths {
		if strings.HasPrefix(path, prefix) {
			count++
		}
	}
	return count
}

func (u *integrationUpstream) Block(path string) (<-chan struct{}, func()) {
	u.mu.Lock()
	u.blockPath = path
	u.arrived = make(chan struct{})
	u.release = make(chan struct{})
	u.blockOnce = &sync.Once{}
	arrived := u.arrived
	u.mu.Unlock()
	return arrived, u.Unblock
}

func (u *integrationUpstream) Unblock() {
	u.mu.Lock()
	release := u.release
	u.release = nil
	u.blockPath = ""
	u.mu.Unlock()
	if release != nil {
		close(release)
	}
}

type mihomoIntegrationFixture struct {
	core         *Core
	desired      Desired
	subscription *integrationSubscription
	upstream     *integrationUpstream
	proxyA       *egresstest.SOCKS5Proxy
	proxyB       *egresstest.SOCKS5Proxy
}

func newMihomoIntegrationFixture(t *testing.T) *mihomoIntegrationFixture {
	t.Helper()
	binary := strings.TrimSpace(os.Getenv("MSU_MIHOMO_BIN"))
	if binary == "" {
		t.Skip("MSU_MIHOMO_BIN is not set; run with the real Linux Mihomo v1.19.34 binary in the same Linux network namespace")
	}
	info, err := os.Stat(binary)
	if err != nil {
		t.Fatalf("stat MSU_MIHOMO_BIN %q: %v", binary, err)
	}
	if info.IsDir() {
		t.Fatalf("MSU_MIHOMO_BIN %q is a directory", binary)
	}

	upstream := newIntegrationUpstream(t)
	proxyA := egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{})
	proxyB := egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{})
	body := integrationProviderBody(
		integrationNode{Name: integrationNodeA, Address: proxyA.Addr()},
		integrationNode{Name: integrationNodeB, Address: proxyB.Addr()},
	)
	subscription := newIntegrationSubscription(t, body)
	core := NewCore(CoreConfig{
		Bin: binary, Dir: t.TempDir(), ControllerPort: integrationReservePort(t),
		PortMin: 1, PortMax: 65535,
	})
	core.startupTimeout = 15 * time.Second
	core.stopTimeout = 2 * time.Second
	core.pollInterval = 20 * time.Millisecond
	core.snapshotInterval = time.Hour
	core.backoffInitial = time.Second
	core.backoffMax = 2 * time.Second
	runCtx, cancelRun := context.WithCancel(context.Background())
	go core.Run(runCtx)
	integrationWait(t, 2*time.Second, func() bool {
		core.mu.RLock()
		defer core.mu.RUnlock()
		return core.started
	}, "core supervisor did not start")
	t.Cleanup(func() {
		core.Stop()
		cancelRun()
	})

	fixture := &mihomoIntegrationFixture{
		core: core, subscription: subscription, upstream: upstream, proxyA: proxyA, proxyB: proxyB,
		desired: Desired{
			Subscriptions: []Subscription{{
				ID: integrationSubscriptionID, Name: "local integration subscription", URL: subscription.server.URL,
				AutoUpdate: false, IntervalMinutes: 30,
			}},
			Profiles: []Profile{
				{ID: integrationProfileA, Name: "account A", Kind: KindSubscription, SubscriptionID: integrationSubscriptionID, NodeName: integrationNodeA, ListenPort: integrationReservePort(t)},
				{ID: integrationProfileB, Name: "account B", Kind: KindSubscription, SubscriptionID: integrationSubscriptionID, NodeName: integrationNodeB, ListenPort: integrationReservePort(t)},
			},
		},
	}
	fixture.apply(t, fixture.desired)
	return fixture
}

func (f *mihomoIntegrationFixture) apply(t *testing.T, desired Desired) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err := f.core.Apply(ctx, desired)
	cancel()
	if err != nil {
		t.Fatalf("Apply real Mihomo config: %v (status=%+v)", err, f.core.Status())
	}
	f.desired = integrationCloneDesired(desired)
	integrationWaitPinned(t, f.core, desired)
}

// client wires the production guardedTransport directly to Core.NodeState.
// Service persistence and Pool caching are outside this core integration layer.
func (f *mihomoIntegrationFixture) client(profile Profile, keepAlive bool) *http.Client {
	base := f.baseTransport(profile, keepAlive)
	guarded := &guardedTransport{
		base: base, profile: profile,
		state: func(p Profile) error { return f.core.NodeState(p.SubscriptionID, p.NodeName) },
	}
	return NewClient(guarded, 6*time.Second)
}

func (f *mihomoIntegrationFixture) rawClient(profile Profile) *http.Client {
	return &http.Client{Transport: f.baseTransport(profile, false), Timeout: 6 * time.Second}
}

func (f *mihomoIntegrationFixture) baseTransport(profile Profile, keepAlive bool) *http.Transport {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.Proxy = http.ProxyURL(&url.URL{
		Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(profile.ListenPort)),
	})
	// Trust only the local httptest server's ephemeral certificate. No public
	// certificate verification is disabled in this test-only transport.
	roots := x509.NewCertPool()
	roots.AddCert(f.upstream.server.Certificate())
	base.TLSClientConfig = &tls.Config{RootCAs: roots}
	base.DisableKeepAlives = !keepAlive
	return base
}

func integrationCloneDesired(desired Desired) Desired {
	desired.Subscriptions = append([]Subscription(nil), desired.Subscriptions...)
	desired.Profiles = append([]Profile(nil), desired.Profiles...)
	return desired
}

func integrationGET(client *http.Client, target string) error {
	response, err := client.Get(target)
	if err != nil {
		return err
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	closeErr := response.Body.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if response.StatusCode != http.StatusOK || string(body) != "ok" {
		return fmt.Errorf("GET %s returned HTTP %d body %q", target, response.StatusCode, body)
	}
	return nil
}

func integrationAssertOnlyTarget(t *testing.T, proxy *egresstest.SOCKS5Proxy, target string, count int) {
	t.Helper()
	if proxy.Count() != count || proxy.TargetCount(target) != count {
		t.Fatalf("SOCKS records = %+v, want exactly %d CONNECTs to %s", proxy.Records(), count, target)
	}
}

func integrationAssertNoNewTraffic(t *testing.T, fixture *mihomoIntegrationFixture, proxyA, proxyB, upstream int) {
	t.Helper()
	if fixture.proxyA.Count() != proxyA || fixture.proxyB.Count() != proxyB || fixture.upstream.Count() != upstream {
		t.Fatalf("failure path generated traffic: node A %d->%d, node B %d->%d, upstream %d->%d",
			proxyA, fixture.proxyA.Count(), proxyB, fixture.proxyB.Count(), upstream, fixture.upstream.Count())
	}
}

func integrationAssertPinned(t *testing.T, core *Core, desired Desired) {
	t.Helper()
	controller, err := core.readyController()
	if err != nil {
		t.Fatalf("ready controller: %v", err)
	}
	for _, profile := range desired.Profiles {
		if err := core.NodeState(profile.SubscriptionID, profile.NodeName); err != nil {
			t.Errorf("NodeState(%s, %s): %v", profile.SubscriptionID, profile.NodeName, err)
		}
		proxy, err := controller.Proxy(context.Background(), profile.ID)
		want := profile.SubscriptionID + "|" + profile.NodeName
		if err != nil || proxy.Now != want {
			t.Errorf("controller group %s now=%q, want %q (err=%v)", profile.ID, proxy.Now, want, err)
		}
	}
}

func integrationWaitPinned(t *testing.T, core *Core, desired Desired) {
	t.Helper()
	var lastErr error
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		lastErr = core.RefreshNodes(ctx)
		if lastErr == nil {
			controller, err := core.readyController()
			if err == nil {
				pinned := true
				for _, profile := range desired.Profiles {
					if core.NodeState(profile.SubscriptionID, profile.NodeName) != nil {
						pinned = false
						break
					}
					proxy, err := controller.Proxy(ctx, profile.ID)
					if err != nil || proxy.Now != profile.SubscriptionID+"|"+profile.NodeName {
						pinned = false
						break
					}
				}
				if pinned {
					cancel()
					return
				}
			}
		}
		cancel()
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("core provider/group snapshot did not become pinned: %v (status=%+v)", lastErr, core.Status())
}

func integrationWait(t *testing.T, timeout time.Duration, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(message)
}

func integrationReservePort(t *testing.T) int {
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

func integrationMihomoPID(t *testing.T, core *Core) int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatalf("read /proc to locate the real core (Linux required): %v", err)
	}
	activePath := filepath.Join(core.cfg.Dir, "active.yaml")
	var matches []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if len(args) == 0 || args[0] != core.cfg.Bin {
			continue
		}
		dirMatch, fileMatch, validation := false, false, false
		for i, arg := range args {
			switch arg {
			case "-t":
				validation = true
			case "-d":
				dirMatch = i+1 < len(args) && args[i+1] == core.cfg.Dir
			case "-f":
				fileMatch = i+1 < len(args) && args[i+1] == activePath
			}
		}
		if dirMatch && fileMatch && !validation {
			matches = append(matches, pid)
		}
	}
	if len(matches) != 1 {
		t.Fatalf("found %d real Mihomo processes for private dir %q, want exactly one", len(matches), core.cfg.Dir)
	}
	return matches[0]
}

func integrationAssertProcLoopbackListener(t *testing.T, port int) {
	t.Helper()
	found := false
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s to verify actual bind address: %v", path, err)
		}
		for _, line := range strings.Split(string(data), "\n")[1:] {
			fields := strings.Fields(line)
			if len(fields) < 4 || fields[3] != "0A" {
				continue
			}
			address, portHex, foundPort := strings.Cut(fields[1], ":")
			if !foundPort {
				continue
			}
			parsedPort, err := strconv.ParseUint(portHex, 16, 16)
			if err != nil || int(parsedPort) != port {
				continue
			}
			found = true
			if path == "/proc/net/tcp6" || address != "0100007F" {
				t.Errorf("port %d listens on non-127.0.0.1 socket %s in %s", port, fields[1], path)
			}
		}
	}
	if !found {
		t.Errorf("port %d has no listening socket in /proc/net/tcp*", port)
	}
}

func integrationAssertNonLoopbackCannotConnect(t *testing.T, ports []int) {
	t.Helper()
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	checked := false
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			var ip net.IP
			switch value := address.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			}
			if ip == nil || ip.To4() == nil || ip.IsLoopback() {
				continue
			}
			checked = true
			for _, port := range ports {
				conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)), 300*time.Millisecond)
				if err == nil {
					_ = conn.Close()
					t.Errorf("port %d accepted a connection through non-loopback interface %s (%s)", port, iface.Name, ip)
				}
			}
		}
	}
	if !checked {
		t.Log("no non-loopback IPv4 interface; /proc socket address assertions still verified every listener")
	}
}
