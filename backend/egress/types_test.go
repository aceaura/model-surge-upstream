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
	var keys map[string]any
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys["password"]; ok {
		t.Fatal("profile view exposed password")
	}
	if _, ok := keys["subscription_id"]; ok {
		t.Fatal("fixed-only profile view exposed legacy subscription field")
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
}

func TestProfileStatus(t *testing.T) {
	p := Profile{Kind: KindFixed}
	if got := p.Status(); got != StatusUntested {
		t.Errorf("fixed status = %q", got)
	}
	p.LastTest = &TestResult{At: time.Now(), OK: false}
	if got := p.Status(); got != StatusTestFailed {
		t.Errorf("failed status = %q", got)
	}
	p.LastTest.OK = true
	if got := p.Status(); got != StatusReady {
		t.Errorf("ready status = %q", got)
	}
}

func TestNewID(t *testing.T) {
	const prefix = "px_"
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
