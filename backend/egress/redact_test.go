package egress

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"
)

func TestRedactURL(t *testing.T) {
	raw := "https://user:pass@sub.example.com:8443/path?token=secret#fragment"
	if got := RedactURL(raw); got != "https://sub.example.com:8443" {
		t.Errorf("RedactURL = %q", got)
	}
	if got := RedactURL("not a URL"); got != "" {
		t.Errorf("invalid URL = %q", got)
	}
}

func TestRedactError(t *testing.T) {
	subURL := "https://sub.example.com/feed?token=token-secret&region=cn"
	cases := []struct {
		name    string
		text    string
		secrets []string
		want    string
	}{
		{"userinfo", "dial http://user:pass@proxy.example.com:8080 failed", nil, "dial http://***@proxy.example.com:8080 failed"},
		{"multiple userinfo", "http://u:p@a https://u2:p2@b", nil, "http://***@a https://***@b"},
		{"full URL", "fetch " + subURL, []string{subURL}, "fetch ***"},
		{"full URL with userinfo", "fetch https://user:pass@example.com/path?token=secret", []string{"https://user:pass@example.com/path?token=secret"}, "fetch ***"},
		{"query token", "upstream rejected token-secret", []string{subURL}, "upstream rejected ***"},
		{"query string", "upstream rejected token=token-secret&region=cn", []string{subURL}, "upstream rejected ***"},
		{"secret twice", "first secret then secret", []string{"secret"}, "first *** then ***"},
		{"empty secret", "unchanged", []string{""}, "unchanged"},
		{"no match", "unchanged", []string{"secret"}, "unchanged"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactError(errors.New(tc.text), tc.secrets...); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRedactEncodedPassword(t *testing.T) {
	password := "p@ss/word with space"
	text := "authentication failed for " + url.QueryEscape(password)
	got := RedactText(text, password)
	if strings.Contains(got, url.QueryEscape(password)) || got != "authentication failed for ***" {
		t.Errorf("encoded password survived: %q", got)
	}
}

func TestRedactWrappedNetworkErrors(t *testing.T) {
	opErr := &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8080}, Err: errors.New("connection refused")}
	err := &url.Error{Op: "Get", URL: "http://user:proxy-password@proxy.example.com:8080", Err: opErr}
	got := RedactError(err, "proxy-password")
	if strings.Contains(got, "proxy-password") || strings.Contains(got, "user:") {
		t.Errorf("wrapped error leaked credentials: %q", got)
	}
	if !strings.Contains(got, "http://***@proxy.example.com:8080") {
		t.Errorf("proxy location was unnecessarily removed: %q", got)
	}
}

func TestRedactErrorNil(t *testing.T) {
	if got := RedactError(nil, "secret"); got != "" {
		t.Errorf("nil error = %q", got)
	}
}

func TestRedactControllerSecretEverywhere(t *testing.T) {
	got := RedactText(fmt.Sprintf("secret=core-secret; retry core-secret"), "core-secret")
	if got != "secret=***; retry ***" {
		t.Errorf("got %q", got)
	}
}
