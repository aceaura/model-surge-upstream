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
		{http.MethodGet, "/admin/egress/proxies", ""},
		{http.MethodPost, "/admin/egress/proxies", `{}`},
		{http.MethodGet, "/admin/egress/proxies/px-one", ""},
		{http.MethodPut, "/admin/egress/proxies/px-one", `{}`},
		{http.MethodDelete, "/admin/egress/proxies/px-one", ""},
		{http.MethodPost, "/admin/egress/proxies/px-one/test", ""},
		{http.MethodPost, "/admin/egress/proxy-test", `{}`},
		{http.MethodPost, "/admin/egress/proxy-import", `{}`},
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

func TestEgressSavedTestAndDraftWithoutPersistence(t *testing.T) {
	manager := newEgressManagerStub()
	manager.profiles["px-saved"] = egress.Profile{ID: "px-saved", Name: "saved", Kind: egress.KindFixed, Scheme: "http", Host: "proxy", Port: 8080}
	manager.savedResult = egress.TestResult{At: time.Now().UTC(), OK: true, LatencyMS: 12}
	server := NewServer(Deps{EgressCatalog: manager, AdminKey: adminKey})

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
	createCalls   int
	nextID        int
	lastTestID    string
	savedResult   egress.TestResult
	draft         egress.Profile
	draftFallback string
}

func newEgressManagerStub() *egressManagerStub {
	return &egressManagerStub{
		profiles: map[string]egress.Profile{}, passwords: map[string]string{}, refs: map[string][]string{},
	}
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
		HasPassword: s.passwords[profile.ID] != "", Summary: profile.Summary(),
		Status: egress.StatusUntested, AccountCount: len(s.refs[profile.ID]),
		CreatedAt: profile.CreatedAt, UpdatedAt: profile.UpdatedAt,
	}
}
