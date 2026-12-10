package proxyplane

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/internal/egresstest"
	"github.com/aceaura/model-surge-upstream/backend/kiro"
	"github.com/aceaura/model-surge-upstream/backend/provider"
	"github.com/aceaura/model-surge-upstream/backend/resolve"
	"github.com/aceaura/model-surge-upstream/backend/ringlog"
)

type proxyPlaneTestProxy interface {
	ProxyURL() *url.URL
	Count() int
	TargetCount(string) int
	Targets() []string
}

type proxyPlaneRoundTripFunc func(*http.Request) (*http.Response, error)

func (f proxyPlaneRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// proxyPlaneRecordingEgress mimics the production pool boundary while using
// real recording proxy transports. Empty proxy IDs always get a direct transport.
type proxyPlaneRecordingEgress struct {
	proxies    map[string]*url.URL
	selectErr  error
	requestErr error

	mu         sync.Mutex
	requested  []string
	roundTrips int
}

func (e *proxyPlaneRecordingEgress) RoundTripper(proxyID string) (http.RoundTripper, error) {
	e.mu.Lock()
	e.requested = append(e.requested, proxyID)
	e.mu.Unlock()
	if e.selectErr != nil {
		return nil, e.selectErr
	}

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	// SOCKS5 records tunnels rather than HTTP requests. Disable reuse so every
	// upstream attempt has a deterministic one-to-one proxy record.
	tr.DisableKeepAlives = true
	if proxyID != "" {
		proxyURL, ok := e.proxies[proxyID]
		if !ok {
			return nil, apperr.New(apperr.EgressUnavailable, "出口代理 "+proxyID+" 不可用")
		}
		tr.Proxy = http.ProxyURL(proxyURL)
	}
	var base http.RoundTripper = tr
	if e.requestErr != nil {
		base = proxyPlaneRoundTripFunc(func(*http.Request) (*http.Response, error) {
			e.mu.Lock()
			e.roundTrips++
			e.mu.Unlock()
			return nil, e.requestErr
		})
	}
	return kiro.NewTransport(base), nil
}

func (e *proxyPlaneRecordingEgress) requestedIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.requested...)
}

func (e *proxyPlaneRecordingEgress) roundTripCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.roundTrips
}

func proxyPlaneEgressTarget(upstreamURL, proxyID string) resolve.ResolvedTarget {
	return resolve.ResolvedTarget{
		ModelID: "egress-alias", Account: "egress-account", ProviderID: "openai.global.api.standard",
		Protocol: provider.ProtocolChatCompletions, BaseURL: upstreamURL, NativeModel: "native",
		ProxyID: proxyID, Headers: map[string]string{"Authorization": "Bearer upstream"},
		RetryMaxAttempts: 3,
	}
}

func proxyPlaneHandler(target resolve.ResolvedTarget, egress Egress) *Handler {
	return NewHandler(testKey, fakeResolver{targets: map[string]resolve.ResolvedTarget{
		target.ModelID: target,
	}}, nil).WithEgress(egress)
}

func sendProxyPlaneChat(t *testing.T, h *Handler, model string, stream bool) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"model":%q,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, model, stream)
	return doRequest(t, h, http.MethodPost, "/v1/chat/completions",
		map[string]string{"Authorization": "Bearer " + testKey}, body)
}

func newProxyPlaneTestProxy(t *testing.T, kind string) proxyPlaneTestProxy {
	t.Helper()
	if kind == "http" {
		return egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	}
	return egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{})
}

func assertProxyPlaneIDs(t *testing.T, egress *proxyPlaneRecordingEgress, want ...string) {
	t.Helper()
	if got := egress.requestedIDs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("requested proxy IDs = %v, want %v", got, want)
	}
}

func TestHandlerAccountEgressNonStreamingAndSSE(t *testing.T) {
	for _, proxyKind := range []string{"http", "socks5"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", proxyKind, stream), func(t *testing.T) {
				options := egresstest.UpstreamOptions{Body: `{"choices":[{"message":{"content":"ok"}}]}`}
				if stream {
					options.Body = ""
					options.SSEData = []string{`{"choices":[{"delta":{"content":"ok"}}]}`, "[DONE]"}
				}
				upstream := egresstest.NewUpstream(t, options)
				proxy := newProxyPlaneTestProxy(t, proxyKind)
				egress := &proxyPlaneRecordingEgress{proxies: map[string]*url.URL{"px-chat": proxy.ProxyURL()}}
				target := proxyPlaneEgressTarget(upstream.URL(), "px-chat")
				rec := sendProxyPlaneChat(t, proxyPlaneHandler(target, egress), target.ModelID, stream)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
				}
				if stream {
					if !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") ||
						!strings.Contains(rec.Body.String(), `"content":"ok"`) || !strings.Contains(rec.Body.String(), "data: [DONE]") {
						t.Fatalf("SSE response changed: headers=%v body=%q", rec.Header(), rec.Body.String())
					}
				} else if rec.Body.String() != options.Body {
					t.Fatalf("non-streaming body = %q, want %q", rec.Body.String(), options.Body)
				}
				if upstream.Count() != 1 || proxy.Count() != 1 || proxy.TargetCount(upstream.Addr()) != 1 {
					t.Fatalf("upstream/proxy/target counts = %d/%d/%d, targets=%v",
						upstream.Count(), proxy.Count(), proxy.TargetCount(upstream.Addr()), proxy.Targets())
				}
				assertProxyPlaneIDs(t, egress, "px-chat")
			})
		}
	}
}

func TestHandlerEmptyProxyIDUsesDirectNotNamedProxy(t *testing.T) {
	for _, proxyKind := range []string{"http", "socks5"} {
		t.Run(proxyKind, func(t *testing.T) {
			upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: `{"ok":true}`})
			named := newProxyPlaneTestProxy(t, proxyKind)
			egress := &proxyPlaneRecordingEgress{proxies: map[string]*url.URL{"px-unused": named.ProxyURL()}}
			target := proxyPlaneEgressTarget(upstream.URL(), "")
			rec := sendProxyPlaneChat(t, proxyPlaneHandler(target, egress), target.ModelID, false)
			if rec.Code != http.StatusOK || upstream.Count() != 1 {
				t.Fatalf("direct request failed: status=%d upstream=%d body=%s", rec.Code, upstream.Count(), rec.Body.String())
			}
			if named.Count() != 0 {
				t.Fatalf("empty proxy ID used named proxy: %v", named.Targets())
			}
			assertProxyPlaneIDs(t, egress, "")
		})
	}
}

func TestHandlerRetriesStayOnAccountEgress(t *testing.T) {
	noRetryWait(t)
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
		StatusCodes: []int{http.StatusServiceUnavailable, http.StatusOK}, Body: `{"ok":true}`,
	})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	egress := &proxyPlaneRecordingEgress{proxies: map[string]*url.URL{"px-retry": proxy.ProxyURL()}}
	target := proxyPlaneEgressTarget(upstream.URL(), "px-retry")
	rec := sendProxyPlaneChat(t, proxyPlaneHandler(target, egress), target.ModelID, false)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"ok":true}` {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if upstream.Count() != 2 || proxy.ForwardCount() != 2 || proxy.TargetCount(upstream.Addr()) != 2 {
		t.Fatalf("retry left account egress: upstream=%d proxy=%d targets=%v", upstream.Count(), proxy.Count(), proxy.Targets())
	}
	// Transport retries rebuild requests but select the account client only once.
	assertProxyPlaneIDs(t, egress, "px-retry")
}

func TestHandlerOAuth401ReplayStaysOnAccountEgress(t *testing.T) {
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
		StatusCodes: []int{http.StatusUnauthorized, http.StatusOK}, Body: `{"ok":true}`,
	})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	egress := &proxyPlaneRecordingEgress{proxies: map[string]*url.URL{"px-oauth": proxy.ProxyURL()}}
	stale := codexTarget(upstream.URL(), "at-stale")
	stale.ProxyID = "px-oauth"
	fresh := codexTarget(upstream.URL(), "at-fresh")
	fresh.ProxyID = "px-oauth"
	resolver := &scriptedResolver{targets: []resolve.ResolvedTarget{stale, fresh}}
	invalidator := &fakeInvalidator{}
	h := NewHandler(testKey, resolver, nil).WithEgress(egress).WithInvalidator(invalidator)
	rec := doRequest(t, h, http.MethodPost, "/v1/responses",
		map[string]string{"Authorization": "Bearer " + testKey}, `{"model":"my-codex","input":"hi"}`)
	if rec.Code != http.StatusOK || upstream.Count() != 2 || proxy.ForwardCount() != 2 {
		t.Fatalf("OAuth replay failed: status=%d upstream=%d proxy=%d body=%s", rec.Code, upstream.Count(), proxy.Count(), rec.Body.String())
	}
	requests := upstream.Requests()
	if requests[0].Header.Get("Authorization") != "Bearer at-stale" || requests[1].Header.Get("Authorization") != "Bearer at-fresh" {
		t.Fatalf("OAuth replay credentials changed incorrectly: %q / %q", requests[0].Header.Get("Authorization"), requests[1].Header.Get("Authorization"))
	}
	if proxy.TargetCount(upstream.Addr()) != 2 || invalidator.calls != 1 || invalidator.token != "at-stale" {
		t.Fatalf("OAuth replay egress/invalidation = %v / %+v", proxy.Targets(), invalidator)
	}
	assertProxyPlaneIDs(t, egress, "px-oauth", "px-oauth")
}

func TestHandlerKiro401ReplayStaysOnAccountEgress(t *testing.T) {
	frames := string(kiroTestFrame("assistantResponseEvent", `{"content":"proxied Kiro"}`)) +
		string(kiroTestFrame("messageStopEvent", `{"stopReason":"end_turn"}`))
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
		StatusCodes: []int{http.StatusUnauthorized, http.StatusOK},
		Headers:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}}, Body: frames,
	})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	egress := &proxyPlaneRecordingEgress{proxies: map[string]*url.URL{"px-kiro": proxy.ProxyURL()}}
	stale := resolve.ResolvedTarget{
		ModelID: "kiro-egress", Account: "kiro-account", ProviderID: kiro.ProviderID,
		Protocol: provider.ProtocolChatCompletions, BaseURL: upstream.URL(), NativeModel: "claude-sonnet-4.5",
		ProxyID: "px-kiro", Headers: kiro.Headers("kiro-stale", ""),
	}
	fresh := stale
	fresh.Headers = kiro.Headers("kiro-fresh", "")
	resolver := &scriptedResolver{targets: []resolve.ResolvedTarget{stale, fresh}}
	invalidator := &fakeInvalidator{}
	h := NewHandler(testKey, resolver, nil).WithEgress(egress).WithInvalidator(invalidator)
	rec := doRequest(t, h, http.MethodPost, "/v1/chat/completions",
		map[string]string{"Authorization": "Bearer " + testKey},
		`{"model":"kiro-egress","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "proxied Kiro") || upstream.Count() != 2 || proxy.ForwardCount() != 2 {
		t.Fatalf("Kiro replay failed: status=%d upstream=%d proxy=%d body=%s", rec.Code, upstream.Count(), proxy.Count(), rec.Body.String())
	}
	requests := upstream.Requests()
	if requests[0].Header.Get("Authorization") != "Bearer kiro-stale" || requests[1].Header.Get("Authorization") != "Bearer kiro-fresh" {
		t.Fatalf("Kiro replay credentials changed incorrectly: %q / %q", requests[0].Header.Get("Authorization"), requests[1].Header.Get("Authorization"))
	}
	if proxy.TargetCount(upstream.Addr()) != 2 || invalidator.calls != 1 || invalidator.token != "kiro-stale" {
		t.Fatalf("Kiro replay egress/invalidation = %v / %+v", proxy.Targets(), invalidator)
	}
	assertProxyPlaneIDs(t, egress, "px-kiro", "px-kiro")
}

func TestHandlerConcurrentAccountsUseSeparateEgress(t *testing.T) {
	upstreamA := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: `{"account":"A"}`})
	upstreamB := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: `{"account":"B"}`})
	proxyA := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	proxyB := egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{})
	egress := &proxyPlaneRecordingEgress{proxies: map[string]*url.URL{
		"px-a": proxyA.ProxyURL(), "px-b": proxyB.ProxyURL(),
	}}
	targetA := proxyPlaneEgressTarget(upstreamA.URL(), "px-a")
	targetA.ModelID = "account-a"
	targetB := proxyPlaneEgressTarget(upstreamB.URL(), "px-b")
	targetB.ModelID = "account-b"
	h := NewHandler(testKey, fakeResolver{targets: map[string]resolve.ResolvedTarget{
		targetA.ModelID: targetA, targetB.ModelID: targetB,
	}}, nil).WithEgress(egress)

	const perAccount = 4
	type result struct {
		model, body string
		status      int
	}
	start := make(chan struct{})
	results := make(chan result, perAccount*2)
	var wg sync.WaitGroup
	for _, model := range []string{targetA.ModelID, targetB.ModelID} {
		for i := 0; i < perAccount; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(
					fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, model)))
				req.Header.Set("Authorization", "Bearer "+testKey)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				results <- result{model: model, status: rec.Code, body: rec.Body.String()}
			}()
		}
	}
	close(start)
	wg.Wait()
	close(results)
	for result := range results {
		wantBody := `{"account":"A"}`
		if result.model == targetB.ModelID {
			wantBody = `{"account":"B"}`
		}
		if result.status != http.StatusOK || result.body != wantBody {
			t.Errorf("model %s: status=%d body=%q, want %q", result.model, result.status, result.body, wantBody)
		}
	}
	if upstreamA.Count() != perAccount || upstreamB.Count() != perAccount ||
		proxyA.Count() != perAccount || proxyB.Count() != perAccount ||
		proxyA.TargetCount(upstreamA.Addr()) != perAccount || proxyA.TargetCount(upstreamB.Addr()) != 0 ||
		proxyB.TargetCount(upstreamB.Addr()) != perAccount || proxyB.TargetCount(upstreamA.Addr()) != 0 {
		t.Fatalf("cross-account egress: upstream=%d/%d proxyA=%v proxyB=%v",
			upstreamA.Count(), upstreamB.Count(), proxyA.Targets(), proxyB.Targets())
	}
}

func TestHandlerEgressUnavailableNoRetryNoDirect(t *testing.T) {
	noRetryWait(t)
	for _, phase := range []string{"select", "round_trip"} {
		t.Run(phase, func(t *testing.T) {
			upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: `{"ok":true}`})
			proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
			unavailable := apperr.New(apperr.EgressUnavailable, "出口代理 px-down 不可用: 节点失效")
			egress := &proxyPlaneRecordingEgress{proxies: map[string]*url.URL{"px-down": proxy.ProxyURL()}}
			if phase == "select" {
				egress.selectErr = unavailable
			} else {
				egress.requestErr = unavailable
			}
			target := proxyPlaneEgressTarget(upstream.URL(), "px-down")
			target.RetryMaxAttempts = 4
			sink := &recordSink{}
			h := NewHandler(testKey, fakeResolver{targets: map[string]resolve.ResolvedTarget{
				target.ModelID: target,
			}}, sink.add).WithEgress(egress)
			beforeLog := ringlog.LastSeq()
			rec := sendProxyPlaneChat(t, h, target.ModelID, false)
			var payload struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode error body: %v; body=%s", err, rec.Body.String())
			}
			if rec.Code != http.StatusBadGateway || payload.Error.Code != string(apperr.EgressUnavailable) ||
				!strings.Contains(payload.Error.Message, "节点失效") {
				t.Fatalf("status/code/message = %d/%q/%q, body=%s", rec.Code, payload.Error.Code, payload.Error.Message, rec.Body.String())
			}
			wantRoundTrips := 0
			if phase == "round_trip" {
				wantRoundTrips = 1
			}
			if upstream.Count() != 0 || proxy.Count() != 0 || egress.roundTripCount() != wantRoundTrips {
				t.Fatalf("unavailable egress retried or fell back: upstream=%d proxy=%d round trips=%d, want %d",
					upstream.Count(), proxy.Count(), egress.roundTripCount(), wantRoundTrips)
			}
			assertProxyPlaneIDs(t, egress, "px-down")
			records := sink.all()
			if len(records) != 1 || records[0].StatusCode != http.StatusBadGateway {
				t.Fatalf("usage records = %+v, want one 502", records)
			}
			foundWarn := false
			for _, entry := range ringlog.Since(beforeLog) {
				if entry.Source == "proxy" && entry.Level == ringlog.LevelWarn && strings.Contains(entry.Msg, string(apperr.EgressUnavailable)) {
					foundWarn = true
				}
			}
			if !foundWarn {
				t.Fatal("egress failure was not written to proxy ringlog")
			}
		})
	}
}

func TestKimiRemoteImageDoesNotUseAccountEgress(t *testing.T) {
	const encodedPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Y9Zq2cAAAAASUVORK5CYII="
	png, err := base64.StdEncoding.DecodeString(encodedPNG)
	if err != nil {
		t.Fatal(err)
	}
	imageUpstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
		Headers: http.Header{"Content-Type": {"image/png"}}, Body: string(png),
	})
	modelUpstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{Body: `{"ok":true}`})
	accountProxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	egress := &proxyPlaneRecordingEgress{proxies: map[string]*url.URL{"px-kimi": accountProxy.ProxyURL()}}
	target := resolve.ResolvedTarget{
		ModelID: "kimi-egress-image", Account: "kimi-account", ProviderID: kimiProviderID,
		Protocol: provider.ProtocolChatCompletions, BaseURL: modelUpstream.URL(), NativeModel: "k3-256k", ProxyID: "px-kimi",
	}
	h := proxyPlaneHandler(target, egress)
	// The loopback image stub replaces only the test dialer; production retains
	// newRemoteImageClient's public-IP and redirect SSRF guards. Its Proxy=nil
	// direct transport proves image retrieval is independent of account egress.
	imageTransport := http.DefaultTransport.(*http.Transport).Clone()
	imageTransport.Proxy = nil
	h.imageClient = &http.Client{Transport: imageTransport, Timeout: remoteImageTimeout}
	rec := doRequest(t, h, http.MethodPost, "/v1/chat/completions",
		map[string]string{"Authorization": "Bearer " + testKey},
		imageRequestBody(t, target.ModelID, imageUpstream.URL()+"/image.png"))
	if rec.Code != http.StatusOK || imageUpstream.Count() != 1 || modelUpstream.Count() != 1 {
		t.Fatalf("image forwarding failed: status=%d image/model upstream=%d/%d body=%s",
			rec.Code, imageUpstream.Count(), modelUpstream.Count(), rec.Body.String())
	}
	if accountProxy.Count() != 1 || accountProxy.TargetCount(modelUpstream.Addr()) != 1 || accountProxy.TargetCount(imageUpstream.Addr()) != 0 {
		t.Fatalf("remote image used account proxy: %v", accountProxy.Targets())
	}
	requests := modelUpstream.Requests()
	if got := capturedImageURL(t, requests[0].Body); !strings.HasPrefix(got, "data:image/png;base64,") {
		t.Fatalf("remote image was not inlined: %q", got)
	}
}
