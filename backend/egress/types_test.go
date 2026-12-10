package egress

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestViewsDoNotExposeSecrets(t *testing.T) {
	profile := ProfileView{ID: "px_1", Name: "office", HasPassword: true}
	raw, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	var profileKeys map[string]any
	if err := json.Unmarshal(raw, &profileKeys); err != nil {
		t.Fatal(err)
	}
	if _, ok := profileKeys["password"]; ok {
		t.Fatal("profile view exposed password")
	}

	subscription := Subscription{ID: "sub_1", Name: "airport", URL: "https://user:pass@example.com/path?token=secret"}.View()
	raw, err = json.Marshal(subscription)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "pass") || strings.Contains(string(raw), "/path") {
		t.Fatalf("subscription view leaked URL: %s", raw)
	}
	var subscriptionKeys map[string]any
	if err := json.Unmarshal(raw, &subscriptionKeys); err != nil {
		t.Fatal(err)
	}
	if _, ok := subscriptionKeys["url"]; ok {
		t.Fatal("subscription view exposed url key")
	}
	if !subscription.HasURL || subscription.URLHost != "example.com" {
		t.Fatalf("subscription view = %+v", subscription)
	}
}

func TestProfileSummary(t *testing.T) {
	fixed := Profile{Kind: KindFixed, Scheme: "socks5h", Host: "proxy.example.com", Port: 1080}
	if got := fixed.Summary(); got != "socks5h proxy.example.com:1080" {
		t.Errorf("fixed summary = %q", got)
	}
	fixed.Host = "[2001:db8::1]"
	if got := fixed.Summary(); got != "socks5h [2001:db8::1]:1080" {
		t.Errorf("IPv6 summary = %q", got)
	}
	sub := Profile{Kind: KindSubscription, SubscriptionName: "主订阅", NodeName: "香港 01"}
	if got := sub.Summary(); got != "主订阅 · 香港 01" {
		t.Errorf("subscription summary = %q", got)
	}
}

func TestProfileStatus(t *testing.T) {
	now := time.Now()
	p := Profile{Kind: KindFixed}
	if got := p.Status(CoreStatus{}, false, false); got != StatusUntested {
		t.Errorf("fixed status = %q", got)
	}
	p.LastTest = &TestResult{At: now, OK: false}
	if got := p.Status(CoreStatus{}, false, false); got != StatusTestFailed {
		t.Errorf("failed status = %q", got)
	}
	p.LastTest.OK = true
	if got := p.Status(CoreStatus{}, false, false); got != StatusReady {
		t.Errorf("ready status = %q", got)
	}

	p = Profile{Kind: KindSubscription}
	if got := p.Status(CoreStatus{State: CoreReady}, false, false); got != StatusSubscriptionMissing {
		t.Errorf("missing subscription status = %q", got)
	}
	if got := p.Status(CoreStatus{State: CoreError}, true, true); got != StatusCoreUnavailable {
		t.Errorf("core status = %q", got)
	}
	if got := p.Status(CoreStatus{State: CoreReady}, true, false); got != StatusNodeMissing {
		t.Errorf("node status = %q", got)
	}
}

func TestNewID(t *testing.T) {
	for _, prefix := range []string{"px_", "sub_"} {
		id := newID(prefix)
		if len(id) != len(prefix)+16 || !strings.HasPrefix(id, prefix) {
			t.Errorf("id = %q", id)
		}
		for _, r := range strings.TrimPrefix(id, prefix) {
			if !strings.ContainsRune("0123456789abcdef", r) {
				t.Errorf("id contains non-hex character: %q", id)
			}
		}
	}
}
