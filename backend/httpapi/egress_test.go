package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/account"
	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/credential"
	"github.com/aceaura/model-surge-upstream/backend/egress"
)

func TestEgressAdminRequiresAuthentication(t *testing.T) {
	manager := newEgressManagerStub()
	server := NewServer(Deps{EgressCatalog: manager, AdminKey: adminKey})
	tests := []struct{ method, path, body string }{
		{http.MethodGet, "/admin/egress/status", ""},
		{http.MethodGet, "/admin/egress/proxies", ""},
		{http.MethodPost, "/admin/egress/proxies", `{}`},
		{http.MethodGet, "/admin/egress/proxies/px-one", ""},
		{http.MethodPut, "/admin/egress/proxies/px-one", `{}`},
		{http.MethodDelete, "/admin/egress/proxies/px-one", ""},
		{http.MethodPost, "/admin/egress/proxies/px-one/test", ""},
		{http.MethodPost, "/admin/egress/proxy-test", `{}`},
		{http.MethodGet, "/admin/egress/subscriptions", ""},
		{http.MethodPost, "/admin/egress/subscriptions", `{}`},
		{http.MethodGet, "/admin/egress/subscriptions/sub-one", ""},
		{http.MethodPut, "/admin/egress/subscriptions/sub-one", `{}`},
		{http.MethodDelete, "/admin/egress/subscriptions/sub-one", ""},
		{http.MethodPost, "/admin/egress/subscriptions/sub-one/refresh", ""},
		{http.MethodGet, "/admin/egress/subscriptions/sub-one/nodes", ""},
		{http.MethodPost, "/admin/egress/subscriptions/sub-one/delay", `{}`},
	}
	for _, test := range tests {
		rec := doEgressRequest(server, test.method, test.path, "", test.body)
		if rec.Code != http.StatusUnauthorized || codeOf(t, rec) != apperr.Unauthorized {
			t.Fatalf("%s %s status=%d body=%s", test.method, test.path, rec.Code, rec.Body.String())
		}
	}
}

func TestEgressFixedCRUDPasswordTriStateAndConflict(t *testing.T) {
	manager := newEgressManagerStub()
	server := NewServer(Deps{EgressCatalog: manager, AdminKey: adminKey})

	created := doEgressRequest(server, http.MethodPost, "/admin/egress/proxies", adminKey,
		`{"kind":"fixed","name":"office","scheme":"http","host":"proxy.example.com","port":8080,"username":"alice","password":"create-secret"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	assertNoEgressSecret(t, created.Body.String(), "create-secret")
	if !strings.Contains(created.Body.String(), `"has_password":true`) || strings.Contains(created.Body.String(), `"password":`) {
		t.Fatalf("create password view=%s", created.Body.String())
	}
	var createdBody struct {
		Proxy egress.ProfileView `json:"proxy"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdBody); err != nil {
		t.Fatal(err)
	}
	id := createdBody.Proxy.ID
	if id == "" || createdBody.Proxy.Summary != "http proxy.example.com:8080" || createdBody.Proxy.Status != egress.StatusUntested {
		t.Fatalf("created proxy=%+v", createdBody.Proxy)
	}

	manager.refs[id] = []string{"z-account", "a-account"}
	listed := doEgressRequest(server, http.MethodGet, "/admin/egress/proxies", adminKey, "")
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), `"account_count":2`) {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
	assertNoEgressSecret(t, listed.Body.String(), "create-secret")
	got := doEgressRequest(server, http.MethodGet, "/admin/egress/proxies/"+id, adminKey, "")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"id":"`+id+`"`) {
		t.Fatalf("get status=%d body=%s", got.Code, got.Body.String())
	}

	updated := doEgressRequest(server, http.MethodPut, "/admin/egress/proxies/"+id, adminKey,
		`{"kind":"fixed","name":"renamed","scheme":"https","host":"new.example.com","port":8443,"username":"alice"}`)
	if updated.Code != http.StatusOK || manager.passwords[id] != "create-secret" || !strings.Contains(updated.Body.String(), `"has_password":true`) {
		t.Fatalf("omitted password status=%d body=%s stored=%q", updated.Code, updated.Body.String(), manager.passwords[id])
	}
	cleared := doEgressRequest(server, http.MethodPut, "/admin/egress/proxies/"+id, adminKey,
		`{"kind":"fixed","name":"renamed","scheme":"https","host":"new.example.com","port":8443,"username":"alice","password":""}`)
	if cleared.Code != http.StatusOK || manager.passwords[id] != "" || !strings.Contains(cleared.Body.String(), `"has_password":false`) {
		t.Fatalf("cleared password status=%d body=%s stored=%q", cleared.Code, cleared.Body.String(), manager.passwords[id])
	}
	kindChange := doEgressRequest(server, http.MethodPut, "/admin/egress/proxies/"+id, adminKey,
		`{"kind":"subscription","name":"renamed"}`)
	if kindChange.Code != http.StatusBadRequest || codeOf(t, kindChange) != apperr.InvalidRequest {
		t.Fatalf("kind change status=%d body=%s", kindChange.Code, kindChange.Body.String())
	}

	conflict := doEgressRequest(server, http.MethodDelete, "/admin/egress/proxies/"+id, adminKey, "")
	if conflict.Code != http.StatusConflict || codeOf(t, conflict) != apperr.InUse {
		t.Fatalf("delete conflict status=%d body=%s", conflict.Code, conflict.Body.String())
	}
	var conflictBody errorEnvelope
	if err := json.Unmarshal(conflict.Body.Bytes(), &conflictBody); err != nil {
		t.Fatal(err)
	}
	if len(conflictBody.Error.Refs) != 2 || conflictBody.Error.Refs[0] != "a-account" || conflictBody.Error.Refs[1] != "z-account" {
		t.Fatalf("refs=%v", conflictBody.Error.Refs)
	}
	manager.refs[id] = nil
	deleted := doEgressRequest(server, http.MethodDelete, "/admin/egress/proxies/"+id, adminKey, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d body=%s", deleted.Code, deleted.Body.String())
	}
	missing := doEgressRequest(server, http.MethodGet, "/admin/egress/proxies/"+id, adminKey, "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing status=%d body=%s", missing.Code, missing.Body.String())
	}
}

func TestEgressStatusSavedTestAndDraftWithoutPersistence(t *testing.T) {
	manager := newEgressManagerStub()
	manager.profiles["px-saved"] = egress.Profile{ID: "px-saved", Name: "saved", Kind: egress.KindFixed, Scheme: "http", Host: "proxy", Port: 8080}
	manager.savedResult = egress.TestResult{At: time.Now().UTC(), OK: true, LatencyMS: 12}
	server := NewServer(Deps{EgressCatalog: manager, AdminKey: adminKey})

	status := doEgressRequest(server, http.MethodGet, "/admin/egress/status", adminKey, "")
	var coreStatus egress.CoreStatus
	if err := json.Unmarshal(status.Body.Bytes(), &coreStatus); err != nil || status.Code != http.StatusOK || coreStatus.State != egress.CoreDisabled {
		t.Fatalf("status=%d body=%s err=%v", status.Code, status.Body.String(), err)
	}
	saved := doEgressRequest(server, http.MethodPost, "/admin/egress/proxies/px-saved/test", adminKey, "")
	if saved.Code != http.StatusOK || manager.lastTestID != "px-saved" || !strings.Contains(saved.Body.String(), `"latency_ms":12`) {
		t.Fatalf("saved test=%d %s id=%s", saved.Code, saved.Body.String(), manager.lastTestID)
	}

	draft := doEgressRequest(server, http.MethodPost, "/admin/egress/proxy-test", adminKey,
		`{"fallback_id":"px-saved","draft":{"kind":"fixed","name":"draft","scheme":"http","host":"proxy","port":8080,"username":"alice","password":"draft-secret"}}`)
	if draft.Code != http.StatusOK || manager.draftFallback != "px-saved" || manager.draft.Password != "draft-secret" {
		t.Fatalf("draft status=%d body=%s fallback=%s draft=%+v", draft.Code, draft.Body.String(), manager.draftFallback, manager.draft)
	}
	if manager.createCalls != 0 || len(manager.profiles) != 1 {
		t.Fatalf("draft persisted profile: creates=%d profiles=%d", manager.createCalls, len(manager.profiles))
	}
	assertNoEgressSecret(t, draft.Body.String(), "draft-secret")

	failed := doEgressRequest(server, http.MethodPost, "/admin/egress/proxy-test", adminKey,
		`{"draft":{"kind":"fixed","name":"draft","scheme":"http","host":"unreachable","port":8080,"username":"alice","password":"unreachable-secret"}}`)
	if failed.Code != http.StatusOK || !strings.Contains(failed.Body.String(), `"ok":false`) {
		t.Fatalf("failed draft status=%d body=%s", failed.Code, failed.Body.String())
	}
	assertNoEgressSecret(t, failed.Body.String(), "unreachable-secret")
	if manager.createCalls != 0 || len(manager.profiles) != 1 {
		t.Fatal("failed draft created state")
	}
}

// stubProxyQuota is exercised through a complete server below without changing
// the shared legacy Quota interface used by older fixtures.
type stubProxyQuota struct {
	*stubQuota
	proxyIDs []string
}

func (s *stubProxyQuota) VerifyBailianWithProxy(ctx context.Context, cred credential.Credential, proxyID string) (credential.Credential, error) {
	s.proxyIDs = append(s.proxyIDs, proxyID)
	return s.VerifyBailian(ctx, cred)
}

func TestBailianVerificationReceivesProxyID(t *testing.T) {
	f := newFixture(t)
	q := &stubProxyQuota{stubQuota: f.quota}
	manager := newEgressManagerStub()
	manager.profiles["px-bailian"] = egress.Profile{ID: "px-bailian", Name: "office", Kind: egress.KindFixed, Scheme: "http", Host: "proxy", Port: 8080}
	f.server = NewServer(Deps{
		Accounts: f.accounts, Models: f.models, Quota: q, UpstreamModels: f.upstream,
		Health: f.health, OAuth: f.oauth, Activity: f.activity, AdminKey: adminKey, EgressCatalog: manager,
	})
	body := `{"name":"bl-proxy","provider_id":"bailian.cn.subscribe.token-plan","proxy_id":"px-bailian","credential":{"kind":"api_key","api_key":"sk-inference","bailian_access_key_id":"private-id","bailian_access_key_secret":"private-secret"}}`
	rec := f.do(t, http.MethodPost, "/admin/accounts", adminKey, body)
	if rec.Code != http.StatusCreated || len(q.proxyIDs) != 1 || q.proxyIDs[0] != "px-bailian" {
		t.Fatalf("verify with proxy status=%d body=%s proxyIDs=%v", rec.Code, rec.Body.String(), q.proxyIDs)
	}
}

func TestBailianMissingEgressFailsBeforeVerification(t *testing.T) {
	f := newFixture(t)
	q := &stubProxyQuota{stubQuota: f.quota}
	manager := newEgressManagerStub()
	f.server = NewServer(Deps{
		Accounts: f.accounts, Models: f.models, Quota: q, UpstreamModels: f.upstream,
		Health: f.health, OAuth: f.oauth, Activity: f.activity, AdminKey: adminKey, EgressCatalog: manager,
	})
	const credentialJSON = `"kind":"api_key","api_key":"sk-inference","bailian_access_key_id":"private-id","bailian_access_key_secret":"private-secret"`
	create := f.do(t, http.MethodPost, "/admin/accounts", adminKey,
		`{"name":"bl-missing","provider_id":"bailian.cn.subscribe.token-plan","proxy_id":"px-missing","verify_bailian":true,"credential":{`+credentialJSON+`}}`)
	if create.Code != http.StatusBadRequest || codeOf(t, create) != apperr.InvalidRequest || len(q.proxyIDs) != 0 {
		t.Fatalf("create missing proxy status=%d body=%s verifications=%v", create.Code, create.Body.String(), q.proxyIDs)
	}
	f.accounts.data["bl-missing"] = account.Account{
		Name: "bl-missing", ProviderID: "bailian.cn.subscribe.token-plan",
		Credential: credential.Credential{Kind: "api_key", APIKey: "sk-inference"}, Enabled: true,
	}
	update := f.do(t, http.MethodPut, "/admin/accounts/bl-missing", adminKey,
		`{"proxy_id":"px-missing","verify_bailian":true,"credential":{`+credentialJSON+`}}`)
	if update.Code != http.StatusBadRequest || codeOf(t, update) != apperr.InvalidRequest || len(q.proxyIDs) != 0 {
		t.Fatalf("update missing proxy status=%d body=%s verifications=%v", update.Code, update.Body.String(), q.proxyIDs)
	}
}

func TestAccountEgressBindingProjectionAndDirectDefault(t *testing.T) {
	f := newFixture(t)
	manager := newEgressManagerStub()
	manager.profiles["px-office"] = egress.Profile{
		ID: "px-office", Name: "office", Kind: egress.KindFixed,
		Scheme: "http", Host: "proxy.example.com", Port: 8080,
	}
	f.server = NewServer(Deps{
		Accounts: f.accounts, Models: f.models, Quota: f.quota, UpstreamModels: f.upstream,
		Health: f.health, OAuth: f.oauth, Activity: f.activity, AdminKey: adminKey, EgressCatalog: manager,
	})

	created := f.do(t, http.MethodPost, "/admin/accounts", adminKey,
		`{"name":"egress-account","provider_id":"openai.global.api.standard","api_key":"sk-egress-test"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create direct account status=%d body=%s", created.Code, created.Body.String())
	}
	decodeView := func(body []byte) accountView {
		var envelope struct {
			Account accountView `json:"account"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Account
	}
	view := decodeView(created.Body.Bytes())
	if view.Name != "egress-account" || view.ProxyID != "" || view.Egress != nil {
		t.Fatalf("omitted create proxy_id is not direct: %+v", view)
	}

	updated := f.do(t, http.MethodPut, "/admin/accounts/egress-account", adminKey, `{"proxy_id":"px-office"}`)
	if updated.Code != http.StatusOK {
		t.Fatalf("bind valid egress status=%d body=%s", updated.Code, updated.Body.String())
	}
	view = decodeView(updated.Body.Bytes())
	if view.ProxyID != "px-office" || view.Egress == nil || view.Egress.Name != "office" || view.Egress.Kind != string(egress.KindFixed) {
		t.Fatalf("updated account egress projection=%+v", view)
	}
	for _, path := range []string{"/admin/accounts/egress-account", "/admin/accounts"} {
		got := f.do(t, http.MethodGet, path, adminKey, "")
		if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"proxy_id":"px-office"`) ||
			!strings.Contains(got.Body.String(), `"egress":{"id":"px-office","name":"office"`) {
			t.Fatalf("GET %s egress projection status=%d body=%s", path, got.Code, got.Body.String())
		}
	}

	cleared := f.do(t, http.MethodPut, "/admin/accounts/egress-account", adminKey, `{}`)
	if cleared.Code != http.StatusOK {
		t.Fatalf("clear egress status=%d body=%s", cleared.Code, cleared.Body.String())
	}
	view = decodeView(cleared.Body.Bytes())
	if view.ProxyID != "" || view.Egress != nil || f.accounts.data["egress-account"].ProxyID != "" {
		t.Fatalf("omitted edit proxy_id is not direct: view=%+v stored=%q", view, f.accounts.data["egress-account"].ProxyID)
	}
}

func doEgressRequest(server http.Handler, method, path, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	return rec
}

func assertNoEgressSecret(t *testing.T, body string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(body, secret) {
			t.Fatalf("response leaked %q: %s", secret, body)
		}
	}
}

type egressManagerStub struct {
	profiles      map[string]egress.Profile
	passwords     map[string]string
	refs          map[string][]string
	nodeTypes     map[string]string
	createCalls   int
	nextID        int
	lastTestID    string
	savedResult   egress.TestResult
	draft         egress.Profile
	draftFallback string
}

func newEgressManagerStub() *egressManagerStub {
	return &egressManagerStub{
		profiles: map[string]egress.Profile{}, passwords: map[string]string{}, refs: map[string][]string{}, nodeTypes: map[string]string{},
	}
}

func (s *egressManagerStub) Status() egress.CoreStatus {
	return egress.CoreStatus{State: egress.CoreDisabled}
}

func (s *egressManagerStub) Summary(id string) *EgressSummary {
	profile, ok := s.profiles[id]
	if !ok {
		return nil
	}
	view := s.view(profile)
	return &EgressSummary{ID: id, Name: view.Name, Kind: string(view.Kind), Summary: view.Summary, Status: string(view.Status)}
}

func (s *egressManagerStub) ListProfileViews(context.Context) ([]egress.ProfileView, error) {
	out := make([]egress.ProfileView, 0, len(s.profiles))
	for _, profile := range s.profiles {
		out = append(out, s.view(profile))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *egressManagerStub) GetProfileView(_ context.Context, id string) (egress.ProfileView, error) {
	profile, ok := s.profiles[id]
	if !ok {
		return egress.ProfileView{}, apperr.New(apperr.NotFound, "not found")
	}
	return s.view(profile), nil
}

func (s *egressManagerStub) CreateFixed(_ context.Context, profile egress.Profile) (egress.ProfileView, error) {
	s.createCalls++
	if profile.Kind == "" {
		profile.Kind = egress.KindFixed
	}
	if err := egress.ValidateFixed(profile); err != nil {
		return egress.ProfileView{}, err
	}
	s.nextID++
	profile.ID = "px-" + string(rune('0'+s.nextID))
	profile.CreatedAt = time.Now().UTC()
	profile.UpdatedAt = profile.CreatedAt
	s.profiles[profile.ID] = profile
	s.passwords[profile.ID] = profile.Password
	return s.view(profile), nil
}

func (s *egressManagerStub) UpdateFixed(_ context.Context, id string, patch egress.FixedPatch) (egress.ProfileView, error) {
	profile, ok := s.profiles[id]
	if !ok {
		return egress.ProfileView{}, apperr.New(apperr.NotFound, "not found")
	}
	if patch.Kind != "" && patch.Kind != profile.Kind {
		return egress.ProfileView{}, apperr.New(apperr.InvalidRequest, "kind cannot change")
	}
	profile.Name, profile.Scheme, profile.Host = patch.Name, patch.Scheme, patch.Host
	profile.Port, profile.Username = patch.Port, patch.Username
	profile.Password = s.passwords[id]
	if patch.Password != nil {
		profile.Password = *patch.Password
	}
	if err := egress.ValidateFixed(profile); err != nil {
		return egress.ProfileView{}, err
	}
	profile.UpdatedAt = time.Now().UTC()
	s.profiles[id] = profile
	s.passwords[id] = profile.Password
	return s.view(profile), nil
}

func (s *egressManagerStub) DeleteProfile(_ context.Context, id string) error {
	if _, ok := s.profiles[id]; !ok {
		return apperr.New(apperr.NotFound, "not found")
	}
	if refs := append([]string(nil), s.refs[id]...); len(refs) > 0 {
		sort.Strings(refs)
		return apperr.WithRefs(apperr.New(apperr.InUse, "in use"), refs)
	}
	delete(s.profiles, id)
	delete(s.passwords, id)
	return nil
}

func (s *egressManagerStub) TestProfile(_ context.Context, id string) (egress.TestResult, error) {
	if _, ok := s.profiles[id]; !ok {
		return egress.TestResult{}, apperr.New(apperr.NotFound, "not found")
	}
	s.lastTestID = id
	return s.savedResult, nil
}

func (s *egressManagerStub) TestDraft(_ context.Context, draft egress.Profile, fallbackID string) (egress.TestResult, error) {
	if err := egress.ValidateFixed(draft); err != nil {
		return egress.TestResult{}, err
	}
	s.draft, s.draftFallback = draft, fallbackID
	if draft.Host == "unreachable" {
		return egress.TestResult{At: time.Now().UTC(), Error: "dial " + draft.Password}, nil
	}
	return egress.TestResult{At: time.Now().UTC(), OK: true, LatencyMS: 3}, nil
}

func (s *egressManagerStub) view(profile egress.Profile) egress.ProfileView {
	return egress.ProfileView{
		ID: profile.ID, Name: profile.Name, Kind: profile.Kind, Scheme: profile.Scheme,
		Host: profile.Host, Port: profile.Port, Username: profile.Username,
		HasPassword: s.passwords[profile.ID] != "", Summary: profile.Summary(), NodeType: s.nodeTypes[profile.ID],
		Status: egress.StatusUntested, AccountCount: len(s.refs[profile.ID]),
		CreatedAt: profile.CreatedAt, UpdatedAt: profile.UpdatedAt,
	}
}

type egressSubscriptionStub struct {
	*egressManagerStub
	subscriptions map[string]egress.Subscription
	lastPatch     egress.SubscriptionPatch
	delayNames    []string
}

func newEgressSubscriptionStub() *egressSubscriptionStub {
	return &egressSubscriptionStub{egressManagerStub: newEgressManagerStub(), subscriptions: map[string]egress.Subscription{}}
}

func (s *egressSubscriptionStub) ListSubscriptions(context.Context) ([]egress.SubscriptionView, error) {
	views := make([]egress.SubscriptionView, 0, len(s.subscriptions))
	for _, subscription := range s.subscriptions {
		views = append(views, subscription.View())
	}
	return views, nil
}

func (s *egressSubscriptionStub) GetSubscription(_ context.Context, id string) (egress.SubscriptionView, error) {
	subscription, ok := s.subscriptions[id]
	if !ok {
		return egress.SubscriptionView{}, apperr.New(apperr.NotFound, "not found")
	}
	return subscription.View(), nil
}

func (s *egressSubscriptionStub) CreateSubscription(_ context.Context, subscription egress.Subscription) (egress.SubscriptionView, error) {
	subscription.ID = "sub_api"
	s.subscriptions[subscription.ID] = subscription
	return subscription.View(), nil
}

func (s *egressSubscriptionStub) UpdateSubscription(_ context.Context, id string, patch egress.SubscriptionPatch) (egress.SubscriptionView, error) {
	s.lastPatch = patch
	subscription := s.subscriptions[id]
	subscription.Name = patch.Name
	if patch.URL != nil {
		subscription.URL = *patch.URL
	}
	s.subscriptions[id] = subscription
	return subscription.View(), nil
}

func (s *egressSubscriptionStub) RefreshSubscription(_ context.Context, id string) (egress.SubscriptionView, error) {
	return s.GetSubscription(context.Background(), id)
}

func (s *egressSubscriptionStub) DeleteSubscription(_ context.Context, id string) error {
	delete(s.subscriptions, id)
	return nil
}

func (s *egressSubscriptionStub) CreateFromNode(_ context.Context, profile egress.Profile) (egress.ProfileView, error) {
	if profile.NodeName == "duplicate" {
		return egress.ProfileView{}, apperr.New(apperr.AlreadyExists, "节点已保存为代理 px_existing (existing)")
	}
	profile.ID = "px_node"
	profile.Kind = egress.KindSubscription
	s.profiles[profile.ID] = profile
	return s.view(profile), nil
}

func (s *egressSubscriptionStub) UpdateNodeProfile(_ context.Context, id string, patch egress.NodeProfilePatch) (egress.ProfileView, error) {
	profile := s.profiles[id]
	profile.Name, profile.NodeName = patch.Name, patch.NodeName
	s.profiles[id] = profile
	return s.view(profile), nil
}

func (s *egressSubscriptionStub) Nodes(context.Context, string, string, string) ([]egress.NodeView, error) {
	latency := 23
	return []egress.NodeView{{Name: "香港 01", Type: "ss", LatencyMS: &latency, Added: true, ProfileID: "px_node"}}, nil
}

func (s *egressSubscriptionStub) Delay(_ context.Context, _ string, names []string) (map[string]egress.DelayResult, error) {
	s.delayNames = append([]string(nil), names...)
	latency := 31
	return map[string]egress.DelayResult{"香港 01": {LatencyMS: &latency}}, nil
}

func TestEgressSubscriptionAPIUsesSafeViews(t *testing.T) {
	manager := newEgressSubscriptionStub()
	server := NewServer(Deps{EgressCatalog: manager, AdminKey: adminKey})
	const secretURL = "https://subscriber.example/feed?token=subscription-secret"

	created := doEgressRequest(server, http.MethodPost, "/admin/egress/subscriptions", adminKey,
		`{"name":"airport","url":"`+secretURL+`","auto_update":true,"interval_minutes":1440}`)
	if created.Code != http.StatusCreated || !strings.Contains(created.Body.String(), `"url_host":"subscriber.example"`) {
		t.Fatalf("create subscription status=%d body=%s", created.Code, created.Body.String())
	}
	assertNoEgressSecret(t, created.Body.String(), secretURL, "subscription-secret")

	listed := doEgressRequest(server, http.MethodGet, "/admin/egress/subscriptions", adminKey, "")
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), `"has_url":true`) {
		t.Fatalf("list subscriptions status=%d body=%s", listed.Code, listed.Body.String())
	}
	assertNoEgressSecret(t, listed.Body.String(), secretURL, "subscription-secret")

	updated := doEgressRequest(server, http.MethodPut, "/admin/egress/subscriptions/sub_api", adminKey,
		`{"name":"renamed","auto_update":false,"interval_minutes":60}`)
	if updated.Code != http.StatusOK || manager.lastPatch.URL != nil || manager.subscriptions["sub_api"].URL != secretURL {
		t.Fatalf("update subscription status=%d body=%s patch=%+v", updated.Code, updated.Body.String(), manager.lastPatch)
	}
	refreshed := doEgressRequest(server, http.MethodPost, "/admin/egress/subscriptions/sub_api/refresh", adminKey, "")
	if refreshed.Code != http.StatusOK {
		t.Fatalf("refresh status=%d body=%s", refreshed.Code, refreshed.Body.String())
	}

	nodes := doEgressRequest(server, http.MethodGet, "/admin/egress/subscriptions/sub_api/nodes?q=%E9%A6%99%E6%B8%AF&type=ss", adminKey, "")
	if nodes.Code != http.StatusOK || !strings.Contains(nodes.Body.String(), `"profile_id":"px_node"`) {
		t.Fatalf("nodes status=%d body=%s", nodes.Code, nodes.Body.String())
	}
	assertNoEgressSecret(t, nodes.Body.String(), "server", "password", "cipher")

	delays := doEgressRequest(server, http.MethodPost, "/admin/egress/subscriptions/sub_api/delay", adminKey, `{"names":["香港 01"]}`)
	if delays.Code != http.StatusOK || !strings.Contains(delays.Body.String(), `"latency_ms":31`) || len(manager.delayNames) != 1 {
		t.Fatalf("delay status=%d body=%s names=%v", delays.Code, delays.Body.String(), manager.delayNames)
	}

	manager.nodeTypes["px_node"] = "Shadowsocks"
	proxy := doEgressRequest(server, http.MethodPost, "/admin/egress/proxies", adminKey,
		`{"kind":"subscription","name":"hk","subscription_id":"sub_api","node_name":"香港 01"}`)
	if proxy.Code != http.StatusCreated || manager.profiles["px_node"].SubscriptionID != "sub_api" || !strings.Contains(proxy.Body.String(), `"node_type":"Shadowsocks"`) {
		t.Fatalf("create node proxy status=%d body=%s", proxy.Code, proxy.Body.String())
	}
	changed := doEgressRequest(server, http.MethodPut, "/admin/egress/proxies/px_node", adminKey,
		`{"kind":"subscription","name":"hk2","subscription_id":"sub_api","node_name":"香港 02"}`)
	if changed.Code != http.StatusOK || manager.profiles["px_node"].NodeName != "香港 02" {
		t.Fatalf("update node proxy status=%d body=%s", changed.Code, changed.Body.String())
	}
	duplicate := doEgressRequest(server, http.MethodPost, "/admin/egress/proxies", adminKey,
		`{"kind":"subscription","name":"duplicate","subscription_id":"sub_api","node_name":"duplicate"}`)
	if duplicate.Code != http.StatusConflict || !strings.Contains(duplicate.Body.String(), "px_existing") {
		t.Fatalf("duplicate status=%d body=%s", duplicate.Code, duplicate.Body.String())
	}

	deleted := doEgressRequest(server, http.MethodDelete, "/admin/egress/subscriptions/sub_api", adminKey, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete subscription status=%d body=%s", deleted.Code, deleted.Body.String())
	}
}
