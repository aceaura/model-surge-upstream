package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/aceaura/model-surge-upstream/backend/credential"
	"github.com/aceaura/model-surge-upstream/backend/egress"
	"github.com/aceaura/model-surge-upstream/backend/internal/egresstest"
	"github.com/aceaura/model-surge-upstream/backend/kiro"
	"github.com/aceaura/model-surge-upstream/backend/modelcheck"
	"github.com/aceaura/model-surge-upstream/backend/provider"
	"github.com/aceaura/model-surge-upstream/backend/resolve"
)

func TestModelAndAccountChecksUseBoundEgress(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: `{}`})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	profile := probeEgressProfile("px-probe", "探测出口", proxy.Addr())
	pool := egress.NewPool(func(id string) (egress.Profile, bool) {
		return profile, id == profile.ID
	})
	t.Cleanup(pool.Close)

	f := newFixture(t)
	id := f.addTestableModel(t, upstream.URL())
	acc := f.accounts.data["probe-1"]
	acc.ProxyID = profile.ID
	f.accounts.data[acc.Name] = acc
	f.server = NewServer(Deps{
		Accounts: f.accounts, Models: f.models,
		Resolver: resolve.NewResolver(f.accounts, f.models),
		Egress:   pool, AdminKey: adminKey,
	})

	for _, path := range []string{"/admin/model-test/" + id, "/admin/account-test/probe-1"} {
		rec := f.do(t, http.MethodPost, path, adminKey, "")
		var result modelcheck.Result
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || !result.OK {
			t.Fatalf("%s: status=%d result=%+v", path, rec.Code, result)
		}
	}
	if proxy.Count() != 2 || upstream.Count() != 2 || proxy.TargetCount(upstream.Addr()) != 2 {
		t.Fatalf("checks did not stay on bound egress: proxy=%d upstream=%d targets=%v", proxy.Count(), upstream.Count(), proxy.Targets())
	}
}

func TestKiroModelAndAccountChecksUseBoundEgress(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/generateAssistantResponse" {
			t.Errorf("path=%q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(probeEvent("assistantResponseEvent", `{"content":"pong"}`))
		_, _ = w.Write(probeEvent("metadataEvent", `{"contextUsagePercentage":1}`))
	}))
	t.Cleanup(upstream.Close)
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	profile := probeEgressProfile("px-kiro", "Kiro 出口", proxy.Addr())
	pool := egress.NewPool(func(id string) (egress.Profile, bool) {
		return profile, id == profile.ID
	})
	t.Cleanup(pool.Close)

	f := newFixture(t)
	id := f.addTestableModel(t, upstream.URL)
	acc := f.accounts.data["probe-1"]
	acc.ProviderID = kiro.ProviderID
	acc.ProxyID = profile.ID
	acc.Credential = credential.Credential{Kind: provider.CredKiroRefresh, RefreshToken: "refresh-token"}
	f.accounts.data[acc.Name] = acc
	m := f.models.data[id]
	m.Protocol, m.NativeModel = provider.ProtocolAnthropic, "claude-sonnet-4.6"
	f.models.data[id] = m
	source := &probeTokenState{accounts: f.accounts}
	f.server = NewServer(Deps{
		Accounts: f.accounts, Models: f.models, Resolver: source,
		OAuth: source, Egress: pool, AdminKey: adminKey,
	})

	for _, path := range []string{"/admin/model-test/" + id, "/admin/account-test/probe-1"} {
		rec := f.do(t, http.MethodPost, path, adminKey, "")
		var result modelcheck.Result
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || !result.OK {
			t.Fatalf("%s: status=%d result=%+v", path, rec.Code, result)
		}
	}
	if proxy.Count() != 2 || proxy.TargetCount(upstream.Listener.Addr().String()) != 2 {
		t.Fatalf("Kiro checks did not use bound egress: %v", proxy.Targets())
	}
}

func TestKiroCheckKeepsEgressFailureReason(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: `{}`})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	profile := probeEgressProfile("px-kiro-down", "Kiro 故障出口", proxy.Addr())
	pool := egress.NewPool(func(id string) (egress.Profile, bool) {
		return profile, id == profile.ID
	}, func(egress.Profile) error { return errors.New("核心离线") })
	t.Cleanup(pool.Close)

	f := newFixture(t)
	id := f.addTestableModel(t, upstream.URL())
	acc := f.accounts.data["probe-1"]
	acc.ProviderID = kiro.ProviderID
	acc.ProxyID = profile.ID
	acc.Credential = credential.Credential{Kind: provider.CredKiroRefresh, RefreshToken: "refresh-token"}
	f.accounts.data[acc.Name] = acc
	m := f.models.data[id]
	m.Protocol, m.NativeModel = provider.ProtocolAnthropic, "claude-sonnet-4.6"
	f.models.data[id] = m
	source := &probeTokenState{accounts: f.accounts}
	f.server = NewServer(Deps{
		Accounts: f.accounts, Models: f.models, Resolver: source,
		OAuth: source, Egress: pool, AdminKey: adminKey,
	})

	rec := f.do(t, http.MethodPost, "/admin/model-test/"+id, adminKey, "")
	var result modelcheck.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || !strings.Contains(result.Error, "出口代理 Kiro 故障出口") || !strings.Contains(result.Error, "核心离线") {
		t.Fatalf("egress reason was lost: %+v", result)
	}
	if proxy.Count() != 0 || upstream.Count() != 0 {
		t.Fatal("failed egress guard allowed network traffic")
	}
}

func TestConcurrentAccountChecksStayOnSeparateEgress(t *testing.T) {
	upstreamA := egresstest.NewUpstream(t, egresstest.UpstreamOptions{})
	upstreamB := egresstest.NewUpstream(t, egresstest.UpstreamOptions{})
	proxyA := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	proxyB := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	profileA := probeEgressProfile("px-a", "账号 A 出口", proxyA.Addr())
	profileB := probeEgressProfile("px-b", "账号 B 出口", proxyB.Addr())
	profiles := map[string]egress.Profile{profileA.ID: profileA, profileB.ID: profileB}
	pool := egress.NewPool(func(id string) (egress.Profile, bool) {
		profile, ok := profiles[id]
		return profile, ok
	})
	t.Cleanup(pool.Close)

	f := newFixture(t)
	for _, item := range []struct {
		name, upstream, proxyID string
	}{{"account-a", upstreamA.URL(), profileA.ID}, {"account-b", upstreamB.URL(), profileB.ID}} {
		f.addTestableAccount(t, item.name, item.upstream)
		acc := f.accounts.data[item.name]
		acc.ProxyID = item.proxyID
		f.accounts.data[item.name] = acc
	}
	f.server = NewServer(Deps{
		Accounts: f.accounts, Models: f.models,
		Resolver: resolve.NewResolver(f.accounts, f.models),
		Egress:   pool, AdminKey: adminKey,
	})

	type outcome struct {
		name   string
		status int
		result modelcheck.Result
		err    error
	}
	outcomes := make(chan outcome, 2)
	var wg sync.WaitGroup
	for _, name := range []string{"account-a", "account-b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/admin/account-test/"+name, nil)
			req.Header.Set("Authorization", "Bearer "+adminKey)
			rec := httptest.NewRecorder()
			f.server.ServeHTTP(rec, req)
			var result modelcheck.Result
			err := json.Unmarshal(rec.Body.Bytes(), &result)
			outcomes <- outcome{name: name, status: rec.Code, result: result, err: err}
		}()
	}
	wg.Wait()
	close(outcomes)
	for got := range outcomes {
		if got.err != nil || got.status != http.StatusOK || !got.result.OK {
			t.Errorf("%s: status=%d result=%+v err=%v", got.name, got.status, got.result, got.err)
		}
	}
	if proxyA.Count() != 1 || proxyA.TargetCount(upstreamA.Addr()) != 1 || proxyA.TargetCount(upstreamB.Addr()) != 0 {
		t.Errorf("account A egress records=%v", proxyA.Targets())
	}
	if proxyB.Count() != 1 || proxyB.TargetCount(upstreamB.Addr()) != 1 || proxyB.TargetCount(upstreamA.Addr()) != 0 {
		t.Errorf("account B egress records=%v", proxyB.Targets())
	}
}

func probeEgressProfile(id, name, addr string) egress.Profile {
	host, rawPort, err := net.SplitHostPort(addr)
	if err != nil {
		panic(err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		panic(fmt.Sprintf("proxy port: %v", err))
	}
	return egress.Profile{ID: id, Name: name, Kind: egress.KindFixed, Scheme: "http", Host: host, Port: port}
}
