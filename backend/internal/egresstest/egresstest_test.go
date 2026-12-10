package egresstest_test

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/internal/egresstest"
)

func TestHTTPProxyForwardRecordsTargetAndRequest(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: `{"ok":true}`})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	client := proxyClient(proxy.ProxyURL(), nil)

	req, err := http.NewRequest(http.MethodPost, upstream.URL()+"/v1/chat?q=1", strings.NewReader(`{"hello":"world"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Test", "forward")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("forward request: %v", err)
	}
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK || body != `{"ok":true}` {
		t.Fatalf("status=%d body=%q", resp.StatusCode, body)
	}
	if proxy.Count() != 1 || proxy.ForwardCount() != 1 || proxy.ConnectCount() != 0 {
		t.Fatalf("counts total=%d forward=%d connect=%d", proxy.Count(), proxy.ForwardCount(), proxy.ConnectCount())
	}
	if got := proxy.TargetCount(upstream.Addr()); got != 1 {
		t.Fatalf("target count=%d, targets=%v", got, proxy.Targets())
	}
	records := proxy.Records()
	if len(records) != 1 || records[0] != (egresstest.ProxyRecord{Kind: egresstest.RecordForward, Target: upstream.Addr()}) {
		t.Fatalf("records=%+v", records)
	}
	requests := upstream.Requests()
	if len(requests) != 1 || requests[0].Method != http.MethodPost || requests[0].RequestURI != "/v1/chat?q=1" {
		t.Fatalf("upstream requests=%+v", requests)
	}
	if string(requests[0].Body) != `{"hello":"world"}` || requests[0].Header.Get("X-Test") != "forward" {
		t.Fatalf("upstream request=%+v", requests[0])
	}
	if requests[0].RemoteAddr == "" {
		t.Fatal("upstream did not record the immediate peer")
	}
}

func TestHTTPProxyBasicAuthentication(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "ok"})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{Username: "alice", Password: "secret"})

	for _, credentials := range []*url.Userinfo{nil, url.UserPassword("alice", "wrong"), url.UserPassword("bob", "secret")} {
		proxyURL := proxy.ProxyURL()
		proxyURL.User = credentials
		resp, err := proxyClient(proxyURL, nil).Get(upstream.URL())
		if err != nil {
			t.Fatalf("unauthenticated request returned transport error: %v", err)
		}
		_ = readBody(t, resp)
		if resp.StatusCode != http.StatusProxyAuthRequired {
			t.Fatalf("credentials=%v status=%d, want 407", credentials, resp.StatusCode)
		}
	}
	if proxy.Count() != 0 || upstream.Count() != 0 {
		t.Fatalf("failed authentication reached proxy log or upstream: proxy=%d upstream=%d", proxy.Count(), upstream.Count())
	}

	resp, err := proxyClient(proxy.ProxyURL(), nil).Get(upstream.URL())
	if err != nil {
		t.Fatal(err)
	}
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK || body != "ok" {
		t.Fatalf("authenticated status=%d body=%q", resp.StatusCode, body)
	}
	if proxy.Count() != 1 || upstream.Count() != 1 {
		t.Fatalf("authenticated counts proxy=%d upstream=%d", proxy.Count(), upstream.Count())
	}
}

func TestHTTPProxyConnectTunnel(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "through "+r.URL.Path)
	}))
	defer upstream.Close()
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	transport := upstream.Client().Transport.(*http.Transport)
	resp, err := proxyClient(proxy.ProxyURL(), transport).Get(upstream.URL + "/tunnel")
	if err != nil {
		t.Fatalf("CONNECT request: %v", err)
	}
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK || body != "through /tunnel" {
		t.Fatalf("status=%d body=%q", resp.StatusCode, body)
	}
	target := upstream.Listener.Addr().String()
	if proxy.Count() != 1 || proxy.ConnectCount() != 1 || proxy.ForwardCount() != 0 || proxy.TargetCount(target) != 1 {
		t.Fatalf("records=%+v", proxy.Records())
	}
}

func TestSOCKS5ProxyConnectAndAuthentication(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "socks ok"})
	proxy := egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{Username: "alice", Password: "secret"})

	resp, err := proxyClient(proxy.ProxyURL(), nil).Get(upstream.URL() + "/connect")
	if err != nil {
		t.Fatalf("SOCKS5 request: %v", err)
	}
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK || body != "socks ok" {
		t.Fatalf("status=%d body=%q", resp.StatusCode, body)
	}
	if proxy.Count() != 1 || proxy.ConnectCount() != 1 || proxy.TargetCount(upstream.Addr()) != 1 {
		t.Fatalf("records=%+v", proxy.Records())
	}

	wrong := proxy.ProxyURL()
	wrong.User = url.UserPassword("alice", "wrong")
	if resp, err := proxyClient(wrong, nil).Get(upstream.URL()); err == nil {
		_ = readBody(t, resp)
		t.Fatal("wrong SOCKS5 password unexpectedly succeeded")
	}
	if proxy.Count() != 1 || upstream.Count() != 1 {
		t.Fatalf("failed authentication changed counts: proxy=%d upstream=%d", proxy.Count(), upstream.Count())
	}
}

func TestSOCKS5RejectsUsernamePassword(t *testing.T) {
	proxy := egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{Username: "alice", Password: "secret"})
	conn, err := net.DialTimeout("tcp", proxy.Addr(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte{0x05, 0x01, 0x02}); err != nil {
		t.Fatal(err)
	}
	var method [2]byte
	if _, err := io.ReadFull(conn, method[:]); err != nil || method != [2]byte{0x05, 0x02} {
		t.Fatalf("method=%v err=%v", method, err)
	}
	auth := append([]byte{0x01, 0x05}, []byte("alice")...)
	auth = append(auth, 0x05)
	auth = append(auth, []byte("wrong")...)
	if _, err := conn.Write(auth); err != nil {
		t.Fatal(err)
	}
	var rejection [2]byte
	if _, err := io.ReadFull(conn, rejection[:]); err != nil || rejection != [2]byte{0x01, 0x01} {
		t.Fatalf("authentication reply=%v err=%v", rejection, err)
	}
	if proxy.Count() != 0 {
		t.Fatalf("rejected authentication was recorded: %+v", proxy.Records())
	}
}

func TestConcurrentAccountsStayOnSeparateProxies(t *testing.T) {
	for _, protocol := range []string{"http", "socks5"} {
		t.Run(protocol, func(t *testing.T) {
			upstreamA := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "A"})
			upstreamB := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: "B"})
			var proxyA, proxyB testProxy
			if protocol == "http" {
				proxyA = egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
				proxyB = egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
			} else {
				proxyA = egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{})
				proxyB = egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{})
			}
			clientA := proxyClient(proxyA.ProxyURL(), nil)
			clientB := proxyClient(proxyB.ProxyURL(), nil)
			// SOCKS5 counts CONNECT tunnels. Prevent HTTP keep-alive from
			// legitimately merging several requests into one tunnel.
			clientA.Transport.(*http.Transport).DisableKeepAlives = true
			clientB.Transport.(*http.Transport).DisableKeepAlives = true

			const requestsPerAccount = 16
			var wg sync.WaitGroup
			errs := make(chan error, requestsPerAccount*2)
			for i := 0; i < requestsPerAccount; i++ {
				wg.Add(2)
				go func(i int) {
					defer wg.Done()
					requestThrough(clientA, upstreamA.URL()+fmt.Sprintf("/account-a/%d", i), "A", errs)
				}(i)
				go func(i int) {
					defer wg.Done()
					requestThrough(clientB, upstreamB.URL()+fmt.Sprintf("/account-b/%d", i), "B", errs)
				}(i)
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				t.Error(err)
			}
			if t.Failed() {
				return
			}

			assertSeparatedProxy(t, proxyA, upstreamA.Addr(), upstreamB.Addr(), requestsPerAccount)
			assertSeparatedProxy(t, proxyB, upstreamB.Addr(), upstreamA.Addr(), requestsPerAccount)
			assertUpstreamPaths(t, upstreamA, "/account-a/", requestsPerAccount)
			assertUpstreamPaths(t, upstreamB, "/account-b/", requestsPerAccount)
		})
	}
}

func TestUpstreamStatusSequenceSSERecordingAndSnapshots(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
		StatusCodes: []int{http.StatusTooManyRequests, http.StatusUnauthorized, http.StatusOK},
		Headers:     http.Header{"X-Stub": {"sequence"}},
		Body:        `{"ok":true}`,
	})
	for i, want := range []int{429, 401, 200, 200} {
		req, err := http.NewRequest(http.MethodPost, upstream.URL()+fmt.Sprintf("/attempt-%d", i), strings.NewReader(fmt.Sprintf("body-%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Attempt", fmt.Sprint(i))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = readBody(t, resp)
		if resp.StatusCode != want || resp.Header.Get("X-Stub") != "sequence" {
			t.Fatalf("attempt=%d status=%d headers=%v", i, resp.StatusCode, resp.Header)
		}
	}
	requests := upstream.Requests()
	if upstream.Count() != 4 || len(requests) != 4 {
		t.Fatalf("request count=%d snapshots=%d", upstream.Count(), len(requests))
	}
	for i, request := range requests {
		if request.RequestURI != fmt.Sprintf("/attempt-%d", i) || string(request.Body) != fmt.Sprintf("body-%d", i) || request.Header.Get("X-Attempt") != fmt.Sprint(i) {
			t.Fatalf("request %d=%+v", i, request)
		}
	}
	requests[0].Header.Set("X-Attempt", "mutated")
	requests[0].Body[0] = 'X'
	last, ok := upstream.LastRequest()
	if !ok || last.RequestURI != "/attempt-3" {
		t.Fatalf("last=%+v ok=%v", last, ok)
	}
	if again := upstream.Requests()[0]; again.Header.Get("X-Attempt") != "0" || string(again.Body) != "body-0" {
		t.Fatalf("snapshot mutation escaped: %+v", again)
	}

	sseUpstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{SSEData: []string{`{"delta":"one"}`, "[DONE]"}})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	resp, err := proxyClient(proxy.ProxyURL(), nil).Get(sseUpstream.URL())
	if err != nil {
		t.Fatal(err)
	}
	wantSSE := "data: {\"delta\":\"one\"}\n\ndata: [DONE]\n\n"
	if body := readBody(t, resp); body != wantSSE || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("SSE content-type=%q body=%q", resp.Header.Get("Content-Type"), body)
	}
	if proxy.ForwardCount() != 1 {
		t.Fatalf("SSE did not use ordinary forwarding: %+v", proxy.Records())
	}
}

func TestStartCloseIsIdempotent(t *testing.T) {
	httpProxy, err := egresstest.StartHTTPProxy(egresstest.HTTPProxyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := httpProxy.Close(); err != nil {
		t.Fatal(err)
	}
	if err := httpProxy.Close(); err != nil {
		t.Fatal(err)
	}

	socksProxy, err := egresstest.StartSOCKS5Proxy(egresstest.SOCKS5ProxyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := socksProxy.Close(); err != nil {
		t.Fatal(err)
	}
	if err := socksProxy.Close(); err != nil {
		t.Fatal(err)
	}
}

type testProxy interface {
	ProxyURL() *url.URL
	Count() int
	TargetCount(string) int
	Targets() []string
}

func proxyClient(proxyURL *url.URL, transport *http.Transport) *http.Client {
	if transport == nil {
		transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	transport.Proxy = http.ProxyURL(proxyURL)
	return &http.Client{Transport: transport, Timeout: 5 * time.Second}
}

func requestThrough(client *http.Client, target, wantBody string, errs chan<- error) {
	resp, err := client.Get(target)
	if err != nil {
		errs <- err
		return
	}
	body, err := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	if err != nil {
		errs <- err
		return
	}
	if closeErr != nil {
		errs <- closeErr
		return
	}
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, []byte(wantBody)) {
		errs <- fmt.Errorf("target=%s status=%d body=%q", target, resp.StatusCode, body)
	}
}

func assertSeparatedProxy(t *testing.T, proxy testProxy, wantTarget, otherTarget string, wantCount int) {
	t.Helper()
	if proxy.Count() != wantCount || proxy.TargetCount(wantTarget) != wantCount || proxy.TargetCount(otherTarget) != 0 {
		t.Fatalf("proxy count=%d targets=%v, want %d requests to %s and none to %s", proxy.Count(), proxy.Targets(), wantCount, wantTarget, otherTarget)
	}
	for _, target := range proxy.Targets() {
		if target != wantTarget {
			t.Fatalf("unexpected cross-account target %q in %v", target, proxy.Targets())
		}
	}
}

func assertUpstreamPaths(t *testing.T, upstream *egresstest.Upstream, prefix string, wantCount int) {
	t.Helper()
	requests := upstream.Requests()
	if len(requests) != wantCount {
		t.Fatalf("upstream request count=%d, want %d", len(requests), wantCount)
	}
	for _, request := range requests {
		if !strings.HasPrefix(request.RequestURI, prefix) || request.RemoteAddr == "" {
			t.Fatalf("unexpected upstream request=%+v", request)
		}
	}
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
