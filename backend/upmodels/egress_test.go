package upmodels

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

type upmodelsEgressRoundTripFunc func(*http.Request) (*http.Response, error)

func (f upmodelsEgressRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type upmodelsRecordingEgress struct {
	base         http.RoundTripper
	err          error
	roundTripErr error

	mu        sync.Mutex
	requested []string
}

func (e *upmodelsRecordingEgress) RoundTripper(proxyID string) (http.RoundTripper, error) {
	e.mu.Lock()
	e.requested = append(e.requested, proxyID)
	e.mu.Unlock()
	if e.err != nil {
		return nil, e.err
	}
	return upmodelsEgressRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if e.roundTripErr != nil {
			return nil, e.roundTripErr
		}
		clone := r.Clone(r.Context())
		clone.Header = r.Header.Clone()
		clone.Header.Set("X-Test-Egress", proxyID)
		return e.base.RoundTrip(clone)
	}), nil
}

func (e *upmodelsRecordingEgress) requestedIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.requested...)
}

func TestListUsesAccountEgress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Test-Egress"); got != "px-models" {
			t.Errorf("egress = %q, want px-models", got)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	defer srv.Close()

	acc := acct("ds", "deepseek.global.api.standard", srv.URL)
	acc.ProxyID = "px-models"
	egress := &upmodelsRecordingEgress{base: srv.Client().Transport}
	lister := New(fakeAccounts{acc.Name: acc}, time.Minute, egress)
	if _, err := lister.List(context.Background(), acc.Name); err != nil {
		t.Fatal(err)
	}
	if got := egress.requestedIDs(); !reflect.DeepEqual(got, []string{"px-models"}) {
		t.Fatalf("requested proxy IDs = %v", got)
	}
}

func TestKiroListPaginationUsesSameAccountEgress(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Test-Egress"); got != "px-kiro" {
			t.Errorf("egress = %q, want px-kiro", got)
		}
		mu.Lock()
		calls++
		page := calls
		mu.Unlock()
		if page == 1 {
			_, _ = w.Write([]byte(`{"models":[{"modelId":"first"}],"nextToken":"next"}`))
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"modelId":"second"}]}`))
	}))
	defer srv.Close()

	acc := kiroAccount(srv.URL)
	acc.ProxyID = "px-kiro"
	egress := &upmodelsRecordingEgress{base: srv.Client().Transport}
	lister := New(fakeAccounts{acc.Name: acc}, time.Minute, egress).
		WithHeaderSource(kiroHeaderFunc(kiroTestHeaders))
	report, err := lister.List(context.Background(), acc.Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Models) != 2 {
		t.Fatalf("models = %+v", report.Models)
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("requests = %d, want two pages", gotCalls)
	}
	// RoundTripper 只在整次 List 开始时选择一次；两页必须复用局部 client。
	if got := egress.requestedIDs(); !reflect.DeepEqual(got, []string{"px-kiro"}) {
		t.Fatalf("requested proxy IDs = %v", got)
	}
}

func TestConcurrentListsUseDistinctAccountEgress(t *testing.T) {
	var mu sync.Mutex
	byEgress := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		byEgress[r.Header.Get("X-Test-Egress")]++
		mu.Unlock()
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	defer srv.Close()

	first := acct("first", "deepseek.global.api.standard", srv.URL)
	first.ProxyID = "px-first"
	second := acct("second", "deepseek.global.api.standard", srv.URL)
	second.ProxyID = "px-second"
	egress := &upmodelsRecordingEgress{base: srv.Client().Transport}
	lister := New(fakeAccounts{first.Name: first, second.Name: second}, time.Minute, egress)

	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, name := range []string{first.Name, second.Name} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := lister.List(context.Background(), name)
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

func TestListEgressUnavailableFailsBeforeUpstream(t *testing.T) {
	for _, duringRequest := range []bool{false, true} {
		t.Run(map[bool]string{false: "select", true: "round trip"}[duringRequest], func(t *testing.T) {
			unavailable := apperr.New(apperr.EgressUnavailable, "出口代理 px-down 不可用: 核心未就绪")
			egress := &upmodelsRecordingEgress{
				base: upmodelsEgressRoundTripFunc(func(*http.Request) (*http.Response, error) {
					t.Error("upstream transport must not be called")
					return nil, errors.New("unexpected request")
				}),
			}
			if duringRequest {
				egress.roundTripErr = unavailable
			} else {
				egress.err = unavailable
			}
			acc := acct("down", "deepseek.global.api.standard", "http://upstream.invalid")
			acc.ProxyID = "px-down"
			lister := New(fakeAccounts{acc.Name: acc}, time.Minute, egress)
			_, err := lister.List(context.Background(), acc.Name)
			if !apperr.Is(err, apperr.EgressUnavailable) || !errors.Is(err, unavailable) {
				t.Fatalf("error = %v, want egress_unavailable", err)
			}
		})
	}
}
