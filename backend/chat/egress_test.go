package chat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
)

type chatEgressTestProxy interface {
	ProxyURL() *url.URL
	Count() int
	TargetCount(string) int
	Targets() []string
}

type chatEgressRoundTripFunc func(*http.Request) (*http.Response, error)

func (f chatEgressRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// chatRecordingEgress returns real HTTP/SOCKS5 proxy transports. It deliberately
// treats an empty ID as direct and never substitutes a named proxy for it.
type chatRecordingEgress struct {
	proxies    map[string]*url.URL
	selectErr  error
	requestErr error

	mu         sync.Mutex
	requested  []string
	roundTrips int
}

func (e *chatRecordingEgress) RoundTripper(proxyID string) (http.RoundTripper, error) {
	e.mu.Lock()
	e.requested = append(e.requested, proxyID)
	e.mu.Unlock()
	if e.selectErr != nil {
		return nil, e.selectErr
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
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
		base = chatEgressRoundTripFunc(func(*http.Request) (*http.Response, error) {
			e.mu.Lock()
			e.roundTrips++
			e.mu.Unlock()
			return nil, e.requestErr
		})
	}
	return kiro.NewTransport(base), nil
}

func (e *chatRecordingEgress) requestedIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.requested...)
}

func (e *chatRecordingEgress) roundTripCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.roundTrips
}

func chatAccountEgressTarget(upstreamURL, proxyID string) resolve.ResolvedTarget {
	return resolve.ResolvedTarget{
		ModelID: "chat-egress", Account: "chat-account", ProviderID: "openai.global.api.standard",
		Protocol: provider.ProtocolChatCompletions, BaseURL: upstreamURL, NativeModel: "native",
		ProxyID: proxyID, Headers: map[string]string{"Authorization": "Bearer upstream"},
	}
}

func newChatEgressTestProxy(t *testing.T, kind string) chatEgressTestProxy {
	t.Helper()
	if kind == "http" {
		return egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	}
	return egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{})
}

func assertChatEgressIDs(t *testing.T, egress *chatRecordingEgress, want ...string) {
	t.Helper()
	if got := egress.requestedIDs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("requested proxy IDs = %v, want %v", got, want)
	}
}

func TestServiceCompleteUsesAccountEgress(t *testing.T) {
	for _, proxyKind := range []string{"http", "socks5"} {
		t.Run(proxyKind, func(t *testing.T) {
			upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
				Body: `{"choices":[{"message":{"content":"via account egress"}}]}`,
			})
			proxy := newChatEgressTestProxy(t, proxyKind)
			egress := &chatRecordingEgress{proxies: map[string]*url.URL{"px-chat": proxy.ProxyURL()}}
			target := chatAccountEgressTarget(upstream.URL(), "px-chat")
			svc := NewService(nil, nil, nil)
			if svc.WithEgress(egress) != svc {
				t.Fatal("WithEgress must return the service")
			}
			reply, finalTarget, err := svc.complete(context.Background(), target, target.ModelID, "session", "", history())
			if err != nil || reply != "via account egress" || !reflect.DeepEqual(finalTarget, target) {
				t.Fatalf("reply=%q final target matches=%t err=%v", reply, reflect.DeepEqual(finalTarget, target), err)
			}
			if upstream.Count() != 1 || proxy.Count() != 1 || proxy.TargetCount(upstream.Addr()) != 1 {
				t.Fatalf("completion bypassed account egress: upstream=%d proxy targets=%v", upstream.Count(), proxy.Targets())
			}
			assertChatEgressIDs(t, egress, "px-chat")
		})
	}
}

func TestServiceCompleteKiroUsesAccountEgress(t *testing.T) {
	frames := string(chatKiroFrame("assistantResponseEvent", `{"content":"Kiro via egress"}`)) +
		string(chatKiroFrame("messageStopEvent", `{"stopReason":"end_turn"}`))
	upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
		Headers: http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}}, Body: frames,
	})
	proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	egress := &chatRecordingEgress{proxies: map[string]*url.URL{"px-kiro-chat": proxy.ProxyURL()}}
	target := resolve.ResolvedTarget{
		ModelID: "chat-kiro-egress", Account: "kiro-chat", ProviderID: kiro.ProviderID,
		Protocol: provider.ProtocolChatCompletions, BaseURL: upstream.URL(), NativeModel: "claude-sonnet-4.5",
		ProxyID: "px-kiro-chat", Headers: kiro.Headers("access", ""),
	}
	svc := NewService(nil, nil, nil).WithEgress(egress)
	reply, _, err := svc.complete(context.Background(), target, target.ModelID, "session", "", history())
	if err != nil || reply != "Kiro via egress" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	if upstream.Count() != 1 || proxy.ForwardCount() != 1 || proxy.TargetCount(upstream.Addr()) != 1 {
		t.Fatalf("Kiro completion bypassed account egress: upstream=%d proxy targets=%v", upstream.Count(), proxy.Targets())
	}
	assertChatEgressIDs(t, egress, "px-kiro-chat")
}

func TestServiceCompleteEmptyProxyIDSkipsNamedProxy(t *testing.T) {
	for _, proxyKind := range []string{"http", "socks5"} {
		t.Run(proxyKind, func(t *testing.T) {
			upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
				Body: `{"choices":[{"message":{"content":"direct"}}]}`,
			})
			named := newChatEgressTestProxy(t, proxyKind)
			egress := &chatRecordingEgress{proxies: map[string]*url.URL{"px-unused": named.ProxyURL()}}
			target := chatAccountEgressTarget(upstream.URL(), "")
			svc := NewService(nil, nil, nil).WithEgress(egress)
			reply, _, err := svc.complete(context.Background(), target, target.ModelID, "session", "", history())
			if err != nil || reply != "direct" || upstream.Count() != 1 {
				t.Fatalf("direct completion failed: reply=%q upstream=%d err=%v", reply, upstream.Count(), err)
			}
			if named.Count() != 0 {
				t.Fatalf("empty proxy ID used named proxy: %v", named.Targets())
			}
			assertChatEgressIDs(t, egress, "")
		})
	}
}

func TestServiceCompleteConcurrentAccountsUseSeparateEgress(t *testing.T) {
	upstreamA := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
		Body: `{"choices":[{"message":{"content":"reply A"}}]}`,
	})
	upstreamB := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
		Body: `{"choices":[{"message":{"content":"reply B"}}]}`,
	})
	proxyA := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
	proxyB := egresstest.NewSOCKS5Proxy(t, egresstest.SOCKS5ProxyOptions{})
	egress := &chatRecordingEgress{proxies: map[string]*url.URL{
		"px-chat-a": proxyA.ProxyURL(), "px-chat-b": proxyB.ProxyURL(),
	}}
	targetA := chatAccountEgressTarget(upstreamA.URL(), "px-chat-a")
	targetA.ModelID = "chat-account-a"
	targetB := chatAccountEgressTarget(upstreamB.URL(), "px-chat-b")
	targetB.ModelID = "chat-account-b"
	svc := NewService(nil, nil, nil).WithEgress(egress)

	const perAccount = 4
	type result struct {
		target resolve.ResolvedTarget
		reply  string
		err    error
	}
	start := make(chan struct{})
	results := make(chan result, perAccount*2)
	var wg sync.WaitGroup
	for _, target := range []resolve.ResolvedTarget{targetA, targetB} {
		for i := 0; i < perAccount; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				reply, _, err := svc.complete(context.Background(), target, target.ModelID, fmt.Sprintf("session-%s", target.ModelID), "", history())
				results <- result{target: target, reply: reply, err: err}
			}()
		}
	}
	close(start)
	wg.Wait()
	close(results)
	for result := range results {
		want := "reply A"
		if result.target.ModelID == targetB.ModelID {
			want = "reply B"
		}
		if result.err != nil || result.reply != want {
			t.Errorf("model %s: reply=%q err=%v, want %q", result.target.ModelID, result.reply, result.err, want)
		}
	}
	if upstreamA.Count() != perAccount || upstreamB.Count() != perAccount ||
		proxyA.Count() != perAccount || proxyB.Count() != perAccount ||
		proxyA.TargetCount(upstreamA.Addr()) != perAccount || proxyA.TargetCount(upstreamB.Addr()) != 0 ||
		proxyB.TargetCount(upstreamB.Addr()) != perAccount || proxyB.TargetCount(upstreamA.Addr()) != 0 {
		t.Fatalf("cross-account chat egress: upstream=%d/%d proxyA=%v proxyB=%v",
			upstreamA.Count(), upstreamB.Count(), proxyA.Targets(), proxyB.Targets())
	}
}

func TestCompleteWithEgressUnavailableDoesNotFallback(t *testing.T) {
	for _, phase := range []string{"select", "round_trip"} {
		t.Run(phase, func(t *testing.T) {
			upstream := egresstest.NewUpstream(t, egresstest.UpstreamOptions{
				Body: `{"choices":[{"message":{"content":"must not arrive"}}]}`,
			})
			proxy := egresstest.NewHTTPProxy(t, egresstest.HTTPProxyOptions{})
			unavailable := apperr.New(apperr.EgressUnavailable, "出口代理 px-chat-down 不可用: 核心未就绪")
			egress := &chatRecordingEgress{proxies: map[string]*url.URL{"px-chat-down": proxy.ProxyURL()}}
			if phase == "select" {
				egress.selectErr = unavailable
			} else {
				egress.requestErr = unavailable
			}
			target := chatAccountEgressTarget(upstream.URL(), "px-chat-down")
			reply, _, status, err := CompleteWithEgress(context.Background(), target, "session", "", history(), egress)
			if err == nil || !apperr.Is(err, apperr.EgressUnavailable) || !errors.Is(err, unavailable) ||
				!strings.Contains(err.Error(), "核心未就绪") || reply != "" || status != 0 {
				t.Fatalf("reply=%q status=%d err=%v, want explicit egress_unavailable", reply, status, err)
			}
			wantRoundTrips := 0
			if phase == "round_trip" {
				wantRoundTrips = 1
			}
			if upstream.Count() != 0 || proxy.Count() != 0 || egress.roundTripCount() != wantRoundTrips {
				t.Fatalf("unavailable chat egress retried or fell back: upstream=%d proxy=%d round trips=%d, want %d",
					upstream.Count(), proxy.Count(), egress.roundTripCount(), wantRoundTrips)
			}
			assertChatEgressIDs(t, egress, "px-chat-down")
		})
	}
}
