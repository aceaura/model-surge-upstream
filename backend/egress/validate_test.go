package egress

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

func validFixed() Profile {
	return Profile{Name: "office", Kind: KindFixed, Scheme: "http", Host: "proxy.example.com", Port: 8080}
}

func TestValidateFixed(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Profile)
		field  string
	}{
		{"empty name", func(p *Profile) { p.Name = " \t\n" }, "name"},
		{"long name", func(p *Profile) { p.Name = strings.Repeat("名", 65) }, "name"},
		{"scheme", func(p *Profile) { p.Scheme = "socks4" }, "scheme"},
		{"port zero", func(p *Profile) { p.Port = 0 }, "port"},
		{"port too large", func(p *Profile) { p.Port = 65536 }, "port"},
		{"empty host", func(p *Profile) { p.Host = "" }, "host"},
		{"scheme host", func(p *Profile) { p.Host = "http://proxy.example.com" }, "host"},
		{"space host", func(p *Profile) { p.Host = "a b" }, "host"},
		{"userinfo host", func(p *Profile) { p.Host = "user@host" }, "host"},
		{"path host", func(p *Profile) { p.Host = "host/path" }, "host"},
		{"query host", func(p *Profile) { p.Host = "host?x=1" }, "host"},
		{"fragment host", func(p *Profile) { p.Host = "host#x" }, "host"},
		{"invalid IPv6", func(p *Profile) { p.Host = "[2001:db8:::1]" }, "host"},
		{"password without username", func(p *Profile) { p.Password = "secret" }, "password"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := validFixed()
			tc.mutate(&p)
			err := ValidateFixed(p)
			if !apperr.Is(err, apperr.InvalidRequest) {
				t.Fatalf("err = %v, want invalid_request", err)
			}
			if !strings.HasPrefix(err.Error(), string(apperr.InvalidRequest)+": "+tc.field+": ") {
				t.Errorf("error does not identify %s: %v", tc.field, err)
			}
		})
	}
}

func TestValidateFixedAccepted(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "proxy.example.com", "2001:db8::1", "[2001:db8::1]"} {
		p := validFixed()
		p.Host = host
		p.Username, p.Password = "user", "secret"
		if err := ValidateFixed(p); err != nil {
			t.Errorf("host %q: %v", host, err)
		}
	}
	for _, port := range []int{1, 65535} {
		p := validFixed()
		p.Port = port
		if err := ValidateFixed(p); err != nil {
			t.Errorf("port %d: %v", port, err)
		}
	}
	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		p := validFixed()
		p.Scheme = scheme
		if err := ValidateFixed(p); err != nil {
			t.Errorf("scheme %q: %v", scheme, err)
		}
	}
	p := validFixed()
	p.Name = strings.Repeat("界", 64)
	if err := ValidateFixed(p); err != nil {
		t.Errorf("64-character name: %v", err)
	}
}

func TestValidateSubscription(t *testing.T) {
	valid := Subscription{Name: "airport", URL: "https://example.com/feed?token=secret", AutoUpdate: true, IntervalMinutes: 1440}
	for _, tc := range []struct {
		name   string
		mutate func(*Subscription)
		field  string
	}{
		{"empty name", func(s *Subscription) { s.Name = " " }, "name"},
		{"long name", func(s *Subscription) { s.Name = strings.Repeat("x", 65) }, "name"},
		{"bad URL", func(s *Subscription) { s.URL = "not a url" }, "url"},
		{"bad scheme", func(s *Subscription) { s.URL = "ftp://example.com/feed" }, "url"},
		{"missing host", func(s *Subscription) { s.URL = "https:///feed" }, "url"},
		{"interval low", func(s *Subscription) { s.IntervalMinutes = 29 }, "interval_minutes"},
		{"interval high", func(s *Subscription) { s.IntervalMinutes = 10081 }, "interval_minutes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := valid
			tc.mutate(&s)
			err := ValidateSubscription(s)
			if !apperr.Is(err, apperr.InvalidRequest) || !strings.Contains(err.Error(), tc.field+":") {
				t.Fatalf("err = %v", err)
			}
		})
	}
	for _, interval := range []int{30, 10080} {
		s := valid
		s.IntervalMinutes = interval
		if err := ValidateSubscription(s); err != nil {
			t.Errorf("interval %d: %v", interval, err)
		}
	}
	for _, rawURL := range []string{"http://example.com/feed", "https://example.com/feed"} {
		s := valid
		s.URL = rawURL
		if err := ValidateSubscription(s); err != nil {
			t.Errorf("URL %q: %v", rawURL, err)
		}
	}
}
