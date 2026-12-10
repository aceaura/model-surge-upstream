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
