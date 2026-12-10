package egress

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/internal/egresstest"
)

func TestPoolDirectIgnoresEnvironmentAndCaches(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "direct"})
	environmentProxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	t.Setenv("HTTP_PROXY", environmentProxy.URL())
	t.Setenv("HTTPS_PROXY", environmentProxy.URL())
	t.Setenv("ALL_PROXY", environmentProxy.URL())

	pool := NewPool(nil)
	t.Cleanup(pool.Close)
	first, err := pool.RoundTripper("")
	if err != nil {
		t.Fatal(err)
	}
	second, err := pool.RoundTripper("")
	if err != nil || first != second {
		t.Fatalf("direct transport was not cached: %v", err)
	}
	assertPoolRequest(t, first, upstream.URL()+"/direct", "direct")
	if environmentProxy.Count() != 0 || upstream.Count() != 1 {
		t.Fatalf("direct request used environment proxy: proxy=%d upstream=%d", environmentProxy.Count(), upstream.Count())
	}
}

func TestPoolHTTPAuthenticationCacheRevisionAndInvalidate(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "ok"})
	firstProxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{Username: "alice", Password: "first-secret"})
	secondProxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	profile := httpProfile("px-one", "one", firstProxy.Addr(), "alice", "first-secret")
	profiles := map[string]Profile{profile.ID: profile}
	pool := NewPool(func(id string) (Profile, bool) {
		p, ok := profiles[id]
		return p, ok
	})
	t.Cleanup(pool.Close)

	first, err := pool.RoundTripper(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	again, err := pool.RoundTripper(profile.ID)
	if err != nil || first != again {
		t.Fatalf("unchanged profile did not reuse transport: %v", err)
	}
	assertPoolRequest(t, first, upstream.URL()+"/first", "ok")
	if firstProxy.Count() != 1 || upstream.Count() != 1 {
		t.Fatalf("authenticated HTTP request did not use proxy: %+v", firstProxy.Records())
	}

	recorder := &closeRecordingTransport{RoundTripper: first}
	pool.mu.Lock()
	pool.entries[profile.ID].rt = recorder
	pool.mu.Unlock()
	changed := profile
	changed.Host, changed.Port = mustSplitProxyAddr(secondProxy.Addr())
	changed.Username, changed.Password = "", ""
	profiles[profile.ID] = changed
	second, err := pool.RoundTripper(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if second == first || recorder.closed != 1 {
		t.Fatalf("revision did not replace and close old transport: closed=%d", recorder.closed)
	}
	assertPoolRequest(t, second, upstream.URL()+"/second", "ok")
	if secondProxy.Count() != 1 || firstProxy.Count() != 1 {
		t.Fatalf("revised profile used wrong proxy: first=%v second=%v", firstProxy.Targets(), secondProxy.Targets())
	}

	recorder = &closeRecordingTransport{RoundTripper: second}
	pool.mu.Lock()
	pool.entries[profile.ID].rt = recorder
	pool.mu.Unlock()
	pool.Invalidate(profile.ID)
	if recorder.closed != 1 {
		t.Fatalf("Invalidate did not close idle connections: %d", recorder.closed)
	}
	delete(profiles, profile.ID)
	if _, err := pool.RoundTripper(profile.ID); !apperr.Is(err, apperr.EgressUnavailable) {
		t.Fatalf("deleted profile error=%v", err)
	}
}

func TestPoolHTTPAuthenticationFailureIsRedacted(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "must-not-arrive"})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{Username: "alice", Password: "correct-secret"})
	profile := httpProfile("px-auth", "auth", proxy.Addr(), "alice", "wrong-secret")
	pool := NewPool(mapLookup(profile))
	t.Cleanup(pool.Close)
	rt, err := pool.RoundTripper(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := NewClient(rt, 2*time.Second).Get(upstream.URL())
	if resp != nil {
		resp.Body.Close()
		t.Fatalf("407 unexpectedly returned as a response: %d", resp.StatusCode)
	}
	if !apperr.Is(err, apperr.UpstreamUnavailable) || !strings.Contains(err.Error(), "出口代理 auth") {
		t.Fatalf("authentication error=%v", err)
	}
	if strings.Contains(err.Error(), "wrong-secret") {
		t.Fatalf("proxy password leaked: %v", err)
	}
	if proxy.Count() != 0 || upstream.Count() != 0 {
		t.Fatalf("failed authentication reached upstream: proxy=%d upstream=%d", proxy.Count(), upstream.Count())
	}
}

func TestPoolSOCKS5AndSOCKS5HAuthentication(t *testing.T) {
	for _, scheme := range []string{"socks5", "socks5h"} {
		t.Run(scheme, func(t *testing.T) {
			upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: scheme})
			proxy := egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{Username: "alice", Password: "correct-secret"})
			host, port := mustSplitProxyAddr(proxy.Addr())
			profile := Profile{ID: "px-socks", Name: scheme, Kind: KindFixed, Scheme: scheme, Host: host, Port: port, Username: "alice", Password: "correct-secret"}
			profiles := map[string]Profile{profile.ID: profile}
			pool := NewPool(func(id string) (Profile, bool) {
				p, ok := profiles[id]
				return p, ok
			})
			t.Cleanup(pool.Close)

			rt, err := pool.RoundTripper(profile.ID)
			if err != nil {
				t.Fatal(err)
			}
			assertPoolRequest(t, rt, upstream.URL()+"/authenticated", scheme)
			if proxy.Count() != 1 || proxy.TargetCount(upstream.Addr()) != 1 {
				t.Fatalf("SOCKS request records=%v", proxy.Records())
			}

			wrong := profile
			wrong.Password = "wrong-secret"
			profiles[profile.ID] = wrong
			rt, err = pool.RoundTripper(profile.ID)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := NewClient(rt, 2*time.Second).Get(upstream.URL() + "/wrong")
			if resp != nil {
				resp.Body.Close()
			}
			if !apperr.Is(err, apperr.UpstreamUnavailable) || strings.Contains(fmt.Sprint(err), "wrong-secret") {
				t.Fatalf("wrong password error=%v", err)
			}
			if proxy.Count() != 1 || upstream.Count() != 1 {
				t.Fatalf("failed SOCKS authentication changed counts: proxy=%d upstream=%d", proxy.Count(), upstream.Count())
			}
		})
	}
}

func TestPoolGuardAndMissingProfileFailClosed(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "must-not-arrive"})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	profile := httpProfile("px-guard", "guarded", proxy.Addr(), "", "")
	profile.Password = ""
	pool := NewPool(mapLookup(profile), func(Profile) error {
		return errors.New("核心离线")
	})
	t.Cleanup(pool.Close)
	rt, err := pool.RoundTripper(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := NewClient(rt, time.Second).Get(upstream.URL())
	if resp != nil {
		resp.Body.Close()
	}
	if !apperr.Is(err, apperr.EgressUnavailable) || !strings.Contains(fmt.Sprint(err), "guarded") {
		t.Fatalf("guard error=%v", err)
	}
	if proxy.Count() != 0 || upstream.Count() != 0 {
		t.Fatalf("guard allowed network traffic: proxy=%d upstream=%d", proxy.Count(), upstream.Count())
	}
	if _, err := pool.RoundTripper("px-missing"); !apperr.Is(err, apperr.EgressUnavailable) {
		t.Fatalf("missing profile error=%v", err)
	}
}

func TestPoolConcurrentProfilesStayOnSeparateProxies(t *testing.T) {
	for _, scheme := range []string{"http", "socks5"} {
		t.Run(scheme, func(t *testing.T) {
			upstreamA := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "A"})
			upstreamB := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "B"})
			var proxyA, proxyB poolRecordingProxy
			var profileA, profileB Profile
			if scheme == "http" {
				a := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
				b := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
				proxyA, proxyB = a, b
				profileA = httpProfile("px-a", "A", a.Addr(), "", "")
				profileB = httpProfile("px-b", "B", b.Addr(), "", "")
			} else {
				a := egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{})
				b := egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{})
				proxyA, proxyB = a, b
				profileA = socksProfile("px-a", "A", a.Addr())
				profileB = socksProfile("px-b", "B", b.Addr())
			}
			profiles := map[string]Profile{profileA.ID: profileA, profileB.ID: profileB}
			pool := NewPool(func(id string) (Profile, bool) {
				p, ok := profiles[id]
				return p, ok
			})
			t.Cleanup(pool.Close)
			rtA, err := pool.RoundTripper(profileA.ID)
			if err != nil {
				t.Fatal(err)
			}
			rtB, err := pool.RoundTripper(profileB.ID)
			if err != nil {
				t.Fatal(err)
			}

			const requests = 8
			errs := make(chan error, requests*2)
			var wg sync.WaitGroup
			for i := 0; i < requests; i++ {
				wg.Add(2)
				go func(i int) {
					defer wg.Done()
					requestPoolPath(rtA, upstreamA.URL()+fmt.Sprintf("/a/%d", i), "A", errs)
				}(i)
				go func(i int) {
					defer wg.Done()
					requestPoolPath(rtB, upstreamB.URL()+fmt.Sprintf("/b/%d", i), "B", errs)
				}(i)
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				t.Error(err)
			}
			assertSeparatedPoolProxy(t, proxyA, upstreamA.Addr(), upstreamB.Addr(), requests)
			assertSeparatedPoolProxy(t, proxyB, upstreamB.Addr(), upstreamA.Addr(), requests)
			if upstreamA.Count() != requests || upstreamB.Count() != requests {
				t.Fatalf("upstream counts A=%d B=%d", upstreamA.Count(), upstreamB.Count())
			}
		})
	}
}

func TestPoolReplacementDoesNotInterruptInflightRequest(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		startOnce.Do(func() { close(started) })
		<-release
		_, _ = io.WriteString(w, "finished")
	}))
	t.Cleanup(upstream.Close)
	firstProxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	secondProxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	profile := httpProfile("px-inflight", "inflight", firstProxy.Addr(), "", "")
	profiles := map[string]Profile{profile.ID: profile}
	pool := NewPool(func(id string) (Profile, bool) {
		p, ok := profiles[id]
		return p, ok
	})
	t.Cleanup(pool.Close)
	oldRT, err := pool.RoundTripper(profile.ID)
	if err != nil {
		t.Fatal(err)
	}

	responseErr := make(chan error, 1)
	go func() {
		resp, err := NewClient(oldRT, 5*time.Second).Get(upstream.URL)
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				err = readErr
			} else if string(body) != "finished" {
				err = fmt.Errorf("body=%q", body)
			}
		}
		responseErr <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("inflight request did not reach upstream")
	}
	changed := profile
	changed.Host, changed.Port = mustSplitProxyAddr(secondProxy.Addr())
	profiles[profile.ID] = changed
	if _, err := pool.RoundTripper(profile.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-responseErr; err != nil {
		t.Fatalf("inflight request was interrupted: %v", err)
	}
}

func TestEffectiveProxyURLSchemesAndIPv6(t *testing.T) {
	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		profile := Profile{ID: "px-url", Name: "url", Kind: KindFixed, Scheme: scheme, Host: "2001:db8::1", Port: 8443, Username: "u", Password: "p"}
		u, err := effectiveProxyURL(profile)
		if err != nil {
			t.Fatalf("scheme=%s: %v", scheme, err)
		}
		if u.Scheme != scheme || u.Host != "[2001:db8::1]:8443" || u.User.String() != "u:p" {
			t.Fatalf("scheme=%s URL=%v", scheme, u)
		}
	}
}

func httpProfile(id, name, addr, username, password string) Profile {
	host, port := mustSplitProxyAddr(addr)
	return Profile{ID: id, Name: name, Kind: KindFixed, Scheme: "http", Host: host, Port: port, Username: username, Password: password}
}

func socksProfile(id, name, addr string) Profile {
	host, port := mustSplitProxyAddr(addr)
	return Profile{ID: id, Name: name, Kind: KindFixed, Scheme: "socks5", Host: host, Port: port}
}

func mustSplitProxyAddr(addr string) (string, int) {
	host, rawPort, err := net.SplitHostPort(addr)
	if err != nil {
		panic(err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		panic(err)
	}
	return host, port
}

func mapLookup(profile Profile) func(string) (Profile, bool) {
	return func(id string) (Profile, bool) {
		return profile, id == profile.ID
	}
}

type closeRecordingTransport struct {
	http.RoundTripper
	closed int
}

func (t *closeRecordingTransport) CloseIdleConnections() { t.closed++ }

func assertPoolRequest(t *testing.T, rt http.RoundTripper, target, wantBody string) {
	t.Helper()
	resp, err := NewClient(rt, 5*time.Second).Get(target)
	if err != nil {
		t.Fatalf("request %s: %v", target, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != wantBody {
		t.Fatalf("status=%d body=%q err=%v", resp.StatusCode, body, err)
	}
}

func requestPoolPath(rt http.RoundTripper, target, wantBody string, errs chan<- error) {
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err == nil {
		req.Close = true
		var resp *http.Response
		resp, err = NewClient(rt, 5*time.Second).Do(req)
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				err = readErr
			} else if resp.StatusCode != http.StatusOK || string(body) != wantBody {
				err = fmt.Errorf("status=%d body=%q", resp.StatusCode, body)
			}
		}
	}
	if err != nil {
		errs <- err
	}
}

type poolRecordingProxy interface {
	Count() int
	TargetCount(string) int
	Targets() []string
}

func assertSeparatedPoolProxy(t *testing.T, proxy poolRecordingProxy, wantTarget, otherTarget string, wantCount int) {
	t.Helper()
	if proxy.Count() != wantCount || proxy.TargetCount(wantTarget) != wantCount || proxy.TargetCount(otherTarget) != 0 {
		t.Fatalf("proxy count=%d targets=%v", proxy.Count(), proxy.Targets())
	}
}
