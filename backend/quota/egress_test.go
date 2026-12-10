package quota

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

type quotaEgressRoundTripFunc func(*http.Request) (*http.Response, error)

func (f quotaEgressRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type quotaRecordingEgress struct {
	base         http.RoundTripper
	target       string
	err          error
	roundTripErr error
}

func (e *quotaRecordingEgress) RoundTripper(proxyID string) (http.RoundTripper, error) {
	if e.err != nil {
		return nil, e.err
	}
	return quotaEgressRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if e.roundTripErr != nil {
			return nil, e.roundTripErr
		}
		clone := r.Clone(r.Context())
		clone.Header = r.Header.Clone()
		clone.Header.Set("X-Test-Egress", proxyID)
		if e.target != "" {
			target, err := url.Parse(e.target)
			if err != nil {
				return nil, err
			}
			clone.URL.Scheme = target.Scheme
			clone.URL.Host = target.Host
			clone.Host = target.Host
		}
		return e.base.RoundTrip(clone)
	}), nil
}

func TestBuiltinQuotaUsesAccountEgress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Test-Egress"); got != "px-builtin" {
			t.Errorf("egress = %q, want px-builtin", got)
		}
		_, _ = w.Write([]byte(`{"balance":5}`))
	}))
	defer srv.Close()

	acc := acct("ds-egress", "deepseek.global.api.standard", srv.URL)
	acc.ProxyID = "px-builtin"
	egress := &quotaRecordingEgress{base: srv.Client().Transport}
	quotas := New(fakeAccounts{acc.Name: acc}, time.Minute, egress)
	if _, err := quotas.Query(context.Background(), acc.Name); err != nil {
		t.Fatal(err)
	}
}

func TestKimiQuotaChainUsesSameAccountEgress(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Test-Egress"); got != "px-kimi" {
			t.Errorf("egress = %q, want px-kimi", got)
		}
		calls.Add(1)
		switch r.URL.Path {
		case "/v1/usages":
			_, _ = w.Write([]byte(`{"usage":{"limit":100,"used":70,"resetTime":"2099-01-01T00:00:00Z"}}`))
		case "/refresh":
			_, _ = w.Write([]byte(`{"accessToken":"web-token"}`))
		case "/stats":
			_, _ = w.Write([]byte(kimiStatsOK))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	useKimiStubs(t, srv.URL+"/refresh", srv.URL+"/stats")

	acc := kimiAcct("kimi-egress", srv.URL, "web-refresh")
	acc.ProxyID = "px-kimi"
	egress := &quotaRecordingEgress{base: srv.Client().Transport}
	quotas := New(fakeAccounts{acc.Name: acc}, time.Minute, egress)
	report, err := quotas.Query(context.Background(), acc.Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Meters) != 2 || calls.Load() != 3 {
		t.Fatalf("meters = %+v, requests = %d; want usage plus monthly over three calls", report.Meters, calls.Load())
	}
}

func TestBailianQuotaUsesAccountEgress(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Test-Egress"); got != "px-bailian" {
			t.Errorf("egress = %q, want px-bailian", got)
		}
		calls.Add(1)
		writeBailianFixture(w, r)
	}))
	defer srv.Close()

	acc := acct("bailian-egress", "bailian.cn.subscribe.token-plan", "https://untrusted.invalid")
	acc.ProxyID = "px-bailian"
	acc.Credential.ConsoleAccessToken = "ct-console"
	egress := &quotaRecordingEgress{base: srv.Client().Transport, target: srv.URL}
	quotas := New(fakeAccounts{acc.Name: acc}, time.Minute, egress)
	if _, err := quotas.Query(context.Background(), acc.Name); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("requests = %d, want all three Bailian quota calls", calls.Load())
	}
}

func TestVerifyBailianWithProxyUsesDraftEgress(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Test-Egress"); got != "px-draft" {
			t.Errorf("egress = %q, want px-draft", got)
		}
		calls.Add(1)
		if r.URL.Path == "/modelstudio/cli/generateAccessToken" {
			_, _ = w.Write([]byte(`{"cliAccessToken":"new-console-token"}`))
			return
		}
		writeBailianFixture(w, r)
	}))
	defer srv.Close()

	egress := &quotaRecordingEgress{base: srv.Client().Transport, target: srv.URL}
	quotas := New(fakeAccounts{}, time.Minute, egress)
	cred, err := quotas.VerifyBailianWithProxy(context.Background(), bailianAuthCredential(), "px-draft")
	if err != nil {
		t.Fatal(err)
	}
	if cred.ConsoleAccessToken != "new-console-token" || calls.Load() != 4 {
		t.Fatalf("credential = %+v, requests = %d; want mint plus three verified quota calls", cred, calls.Load())
	}
}

func TestConcurrentQuotaQueriesUseDistinctAccountEgress(t *testing.T) {
	var mu sync.Mutex
	byEgress := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		byEgress[r.Header.Get("X-Test-Egress")]++
		mu.Unlock()
		_, _ = w.Write([]byte(`{"balance":5}`))
	}))
	defer srv.Close()

	first := acct("quota-first", "deepseek.global.api.standard", srv.URL)
	first.ProxyID = "px-first"
	second := acct("quota-second", "deepseek.global.api.standard", srv.URL)
	second.ProxyID = "px-second"
	egress := &quotaRecordingEgress{base: srv.Client().Transport}
	quotas := New(fakeAccounts{first.Name: first, second.Name: second}, time.Minute, egress)

	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, name := range []string{first.Name, second.Name} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := quotas.Query(context.Background(), name)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(byEgress, map[string]int{"px-first": 1, "px-second": 1}) {
		t.Fatalf("requests by egress = %v", byEgress)
	}
}

func TestQuotaEgressUnavailableIncludesReasonAndSkipsUpstream(t *testing.T) {
	for _, duringRequest := range []bool{false, true} {
		t.Run(map[bool]string{false: "select", true: "round trip"}[duringRequest], func(t *testing.T) {
			var upstreamCalls atomic.Int32
			unavailable := apperr.New(apperr.EgressUnavailable, "出口代理 px-down 不可用: 节点失效")
			egress := &quotaRecordingEgress{
				base: quotaEgressRoundTripFunc(func(*http.Request) (*http.Response, error) {
					upstreamCalls.Add(1)
					return nil, errors.New("unexpected request")
				}),
			}
			if duringRequest {
				egress.roundTripErr = unavailable
			} else {
				egress.err = unavailable
			}
			acc := acct("quota-down", "deepseek.global.api.standard", "http://upstream.invalid")
			acc.ProxyID = "px-down"
			quotas := New(fakeAccounts{acc.Name: acc}, time.Minute, egress)
			_, err := quotas.Query(context.Background(), acc.Name)
			if !apperr.Is(err, apperr.EgressUnavailable) || !errors.Is(err, unavailable) {
				t.Fatalf("error = %v, want egress_unavailable with proxy reason", err)
			}
			if upstreamCalls.Load() != 0 {
				t.Fatal("unavailable egress must fail before the upstream request")
			}
		})
	}
}
