package oauth

import (
	"context"
	"errors"
	"io"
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

type oauthEgressRoundTripFunc func(*http.Request) (*http.Response, error)

func (f oauthEgressRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type oauthRecordingEgress struct {
	base         http.RoundTripper
	target       string
	err          error
	roundTripErr error

	mu        sync.Mutex
	requested []string
}

func (e *oauthRecordingEgress) RoundTripper(proxyID string) (http.RoundTripper, error) {
	e.mu.Lock()
	e.requested = append(e.requested, proxyID)
	e.mu.Unlock()
	if e.err != nil {
		return nil, e.err
	}
	return oauthEgressRoundTripFunc(func(r *http.Request) (*http.Response, error) {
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

func (e *oauthRecordingEgress) requestedIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.requested...)
}

func TestOAuthRefreshUsesAccountEgressAndDirectDefault(t *testing.T) {
	for _, proxyID := range []string{"px-oauth", ""} {
		t.Run("proxy="+proxyID, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("X-Test-Egress"); got != proxyID {
					t.Errorf("egress = %q, want %q", got, proxyID)
				}
				okToken(w, "at-new", "rt-rotated", 3600)
			}))
			defer srv.Close()

			store := &fakeStore{}
			egress := &oauthRecordingEgress{base: srv.Client().Transport}
			manager := NewManager(store, egress)
			manager.tokenURL = srv.URL
			acc := accWith(oauthCred("", time.Time{}))
			acc.ProxyID = proxyID
			token, err := manager.AccessToken(context.Background(), acc)
			if err != nil || token != "at-new" {
				t.Fatalf("token = %q, err = %v", token, err)
			}
			if got := egress.requestedIDs(); !reflect.DeepEqual(got, []string{proxyID}) {
				t.Fatalf("requested proxy IDs = %v", got)
			}
			if store.last().AccessToken != "at-new" {
				t.Fatal("successful refresh was not persisted")
			}
		})
	}
}

func TestKiroRefreshUsesAccountEgressAndDirectDefault(t *testing.T) {
	for _, proxyID := range []string{"px-kiro", ""} {
		t.Run("proxy="+proxyID, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("X-Test-Egress"); got != proxyID {
					t.Errorf("egress = %q, want %q", got, proxyID)
				}
				_, _ = io.WriteString(w, `{"accessToken":"at-new","refreshToken":"rt-rotated","expiresIn":3600}`)
			}))
			defer srv.Close()

			store := &fakeStore{}
			egress := &oauthRecordingEgress{base: srv.Client().Transport, target: srv.URL}
			manager := NewManager(store, egress)
			acc := kiroAccount()
			acc.ProxyID = proxyID
			token, err := manager.AccessToken(context.Background(), acc)
			if err != nil || token != "at-new" {
				t.Fatalf("token = %q, err = %v", token, err)
			}
			if got := egress.requestedIDs(); !reflect.DeepEqual(got, []string{proxyID}) {
				t.Fatalf("requested proxy IDs = %v", got)
			}
			if store.last().RefreshToken != "rt-rotated" {
				t.Fatal("successful Kiro refresh was not persisted")
			}
		})
	}
}

func TestRefreshEgressUnavailableDoesNotPersistToken(t *testing.T) {
	for _, kind := range []string{"oauth", "kiro"} {
		t.Run(kind, func(t *testing.T) {
			var upstreamCalls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				upstreamCalls.Add(1)
				okToken(w, "must-not-be-written", "", 3600)
			}))
			defer srv.Close()

			unavailable := apperr.New(apperr.EgressUnavailable, "出口代理 px-down 不可用: 入站未监听")
			egress := &oauthRecordingEgress{base: srv.Client().Transport}
			if kind == "kiro" {
				// Kiro 覆盖请求期 guard 失败，确认 fmt.Errorf 包装仍保留领域错误。
				egress.roundTripErr = unavailable
			} else {
				egress.err = unavailable
			}
			store := &fakeStore{}
			manager := NewManager(store, egress)
			manager.tokenURL = srv.URL
			var acc = accWith(oauthCred("", time.Time{}))
			if kind == "kiro" {
				acc = kiroAccount()
			}
			acc.ProxyID = "px-down"
			_, err := manager.AccessToken(context.Background(), acc)
			if !apperr.Is(err, apperr.EgressUnavailable) || !errors.Is(err, unavailable) {
				t.Fatalf("error = %v, want egress_unavailable", err)
			}
			if upstreamCalls.Load() != 0 {
				t.Fatal("unavailable egress must not reach the token endpoint")
			}
			if len(store.saved) != 0 {
				t.Fatalf("failed refresh persisted credentials: %+v", store.saved)
			}
			if manager.NeedsReauth(acc.Name) {
				t.Fatal("egress failure is transient and must not mark reauthorization")
			}
		})
	}
}
