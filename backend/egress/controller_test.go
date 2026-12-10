package egress

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

func TestControllerEndpointsAndSafeViews(t *testing.T) {
	const secret = "controller-secret"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if got := r.Header.Get("Authorization"); got != "Bearer "+secret {
			t.Errorf("Authorization = %q", got)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/version":
			_, _ = w.Write([]byte(`{"version":"1.19.34"}`))
		case r.URL.Path == "/configs":
			if r.Method != http.MethodPut || r.URL.Query().Get("force") != "true" {
				t.Errorf("reload request = %s %s", r.Method, r.URL.String())
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["path"] != "/private/active.yaml" {
				t.Errorf("reload body = %+v, %v", body, err)
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/providers/proxies":
			_, _ = w.Write([]byte(`{"providers":{"sub_a":{"type":"http","updatedAt":"2026-12-09T17:20:00Z","proxies":[{"name":"sub_a|香港 01","type":"Shadowsocks","history":[{"delay":100},{"delay":152}],"server":"10.0.0.1","password":"node-secret"}]}}}`))
		case strings.HasSuffix(r.URL.Path, "/healthcheck"):
			if r.URL.Query().Get("url") != "https://example.test/204?a=b" || r.URL.Query().Get("timeout") != "1500" {
				t.Errorf("delay query = %s", r.URL.RawQuery)
			}
			wantPath := "/providers/proxies/" + url.PathEscape("sub_a") + "/" + url.PathEscape("sub_a|香港 /a?#") + "/healthcheck"
			if r.URL.EscapedPath() != wantPath {
				t.Errorf("delay path = %q, want %q", r.URL.EscapedPath(), wantPath)
			}
			_, _ = w.Write([]byte(`{"delay":88}`))
		case strings.HasPrefix(r.URL.Path, "/providers/proxies/"):
			if got := strings.TrimPrefix(r.URL.EscapedPath(), "/providers/proxies/"); got != url.PathEscape("sub_a") {
				t.Errorf("provider path = %q", got)
			}
			if r.Method == http.MethodPut {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_, _ = w.Write([]byte(`{"type":"http","updatedAt":"2026-12-09T17:20:00Z","proxies":[{"name":"sub_a|香港 01","type":"Shadowsocks","history":[{"delay":0}]}]}`))
		case strings.HasPrefix(r.URL.Path, "/proxies/"):
			if !strings.Contains(r.URL.EscapedPath(), url.PathEscape("香港 /a?#")) {
				t.Errorf("proxy path was not escaped: %s", r.URL.EscapedPath())
			}
			_, _ = w.Write([]byte(`{"name":"香港 /a?#","type":"Selector","now":"sub_a|香港 01"}`))
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	ctl := newController(server.URL, secret)
	ctx := context.Background()
	version, err := ctl.Version(ctx)
	if err != nil || version != "1.19.34" {
		t.Fatalf("Version = %q, %v", version, err)
	}
	if err := ctl.Reload(ctx, "/private/active.yaml"); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	providers, err := ctl.Providers(ctx)
	if err != nil {
		t.Fatalf("Providers: %v", err)
	}
	provider := providers["sub_a"]
	if provider.UpdatedAt.IsZero() || len(provider.Nodes) != 1 {
		t.Fatalf("provider = %+v", provider)
	}
	node := provider.Nodes[0]
	if node.Name != "香港 01" || node.Type != "Shadowsocks" || node.LatencyMS == nil || *node.LatencyMS != 152 {
		t.Errorf("safe node = %+v", node)
	}
	single, err := ctl.Provider(ctx, "sub_a")
	if err != nil || len(single.Nodes) != 1 || !single.Nodes[0].Timeout {
		t.Fatalf("Provider = %+v, %v", single, err)
	}
	if err := ctl.UpdateProvider(ctx, "sub_a"); err != nil {
		t.Fatalf("UpdateProvider: %v", err)
	}
	proxy, err := ctl.Proxy(ctx, "香港 /a?#")
	if err != nil || proxy.Now != "sub_a|香港 01" {
		t.Fatalf("Proxy = %+v, %v", proxy, err)
	}
	delay, err := ctl.Delay(ctx, "sub_a", "香港 /a?#", "https://example.test/204?a=b", 1500*time.Millisecond)
	if err != nil || delay != 88 {
		t.Fatalf("Delay = %d, %v", delay, err)
	}
	if calls.Load() != 7 {
		t.Errorf("calls = %d, want 7", calls.Load())
	}
	if transport := ctl.client.Transport.(*http.Transport); transport.Proxy != nil {
		t.Error("controller transport must ignore environment proxies")
	}
}

func TestControllerErrorsAreCodedAndRedacted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"server":"10.2.3.4","password":"node-secret","token":"controller-secret"}`))
	}))
	defer server.Close()
	ctl := newController(server.URL, "controller-secret")
	_, err := ctl.Version(context.Background())
	if err == nil || !apperr.Is(err, apperr.UpstreamUnavailable) {
		t.Fatalf("Version error = %v", err)
	}
	for _, secret := range []string{"10.2.3.4", "node-secret", "controller-secret", "password", "server"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error contains response secret %q: %v", secret, err)
		}
	}
	if !strings.Contains(err.Error(), "HTTP 500") {
		t.Errorf("error should retain status: %v", err)
	}
}

func TestControllerDoesNotFollowRedirects(t *testing.T) {
	var redirected atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		redirected.Store(true)
	}))
	defer server.Close()
	ctl := newController(server.URL, "secret")
	if _, err := ctl.Version(context.Background()); err == nil {
		t.Fatal("redirect should be an error")
	}
	if redirected.Load() {
		t.Fatal("controller followed redirect")
	}
}
