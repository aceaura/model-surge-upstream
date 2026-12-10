package egress

import (
	"errors"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRenderGoldenSingleSubscription(t *testing.T) {
	got, err := Render(Desired{
		Secret: "test-secret", ControllerPort: 17889,
		Subscriptions: []Subscription{{ID: "sub_ab12", URL: "https://sub.example.test/feed?token=secret", AutoUpdate: true, IntervalMinutes: 1440}},
		Profiles:      []Profile{{ID: "px_cd34", Kind: KindSubscription, SubscriptionID: "sub_ab12", NodeName: "香港 01", ListenPort: 17890}},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := `mode: rule
log-level: warning
allow-lan: false
bind-address: 127.0.0.1
ipv6: true
external-controller: 127.0.0.1:17889
secret: test-secret
profile:
  store-selected: false
  store-fake-ip: false
proxy-providers:
  sub_ab12:
    type: http
    url: https://sub.example.test/feed?token=secret
    path: ./providers/sub_ab12.yaml
    interval: 86400
    proxy: DIRECT
    size-limit: 10485760
    header:
      User-Agent:
        - mihomo/1.19.34
    override:
      additional-prefix: sub_ab12|
    health-check:
      enable: false
proxy-groups:
  - name: px_cd34
    type: select
    proxies:
      - REJECT
    use:
      - sub_ab12
    default-selected: sub_ab12|香港 01
    empty-fallback: REJECT
listeners:
  - name: px_cd34
    type: mixed
    listen: 127.0.0.1
    port: 17890
    proxy: px_cd34
rules:
  - MATCH,REJECT
`
	if string(got) != want {
		t.Fatalf("golden mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestRenderPrefixesSameNodeAcrossSubscriptions(t *testing.T) {
	data, err := Render(Desired{
		Secret: "s", ControllerPort: 17889,
		Subscriptions: []Subscription{
			{ID: "sub_b", URL: "https://b.example", AutoUpdate: true, IntervalMinutes: 30},
			{ID: "sub_a", URL: "https://a.example", AutoUpdate: true, IntervalMinutes: 30},
		},
		Profiles: []Profile{
			{ID: "px_b", Kind: KindSubscription, SubscriptionID: "sub_b", NodeName: "同名", ListenPort: 17891},
			{ID: "px_a", Kind: KindSubscription, SubscriptionID: "sub_a", NodeName: "同名", ListenPort: 17890},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	var doc renderDocument
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.ProxyProviders["sub_a"].Override.AdditionalPrefix != "sub_a|" || doc.ProxyProviders["sub_b"].Override.AdditionalPrefix != "sub_b|" {
		t.Fatalf("prefixes: %+v", doc.ProxyProviders)
	}
	if len(doc.ProxyGroups) != 2 || doc.ProxyGroups[0].Name != "px_a" || doc.ProxyGroups[1].Name != "px_b" {
		t.Fatalf("groups are not deterministic: %+v", doc.ProxyGroups)
	}
	for _, group := range doc.ProxyGroups {
		if group.EmptyFallback != "REJECT" {
			t.Errorf("group %s can fall back instead of failing closed", group.Name)
		}
	}
}

func TestRenderAutoUpdateDisabledAndLiteralDefaultSelection(t *testing.T) {
	node := `a|b.(x)[y]+?`
	data, err := Render(Desired{
		Secret: "s", ControllerPort: 17889,
		Subscriptions: []Subscription{{ID: "sub_a", URL: "https://a.example", AutoUpdate: false, IntervalMinutes: 60}},
		Profiles:      []Profile{{ID: "px_a", Kind: KindSubscription, SubscriptionID: "sub_a", NodeName: node, ListenPort: 17890}},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	var doc renderDocument
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc.ProxyProviders["sub_a"].Interval; got != 0 {
		t.Errorf("interval = %d, want 0", got)
	}
	want := "sub_a|" + node
	if got := doc.ProxyGroups[0].DefaultSelected; got != want {
		t.Errorf("default-selected = %q, want %q", got, want)
	}
	if got := doc.ProxyGroups[0].Proxies; len(got) != 1 || got[0] != "REJECT" {
		t.Errorf("static fallback proxies = %v, want [REJECT]", got)
	}
}

func TestRenderNoSubscription(t *testing.T) {
	data, err := Render(Desired{})
	if !errors.Is(err, ErrNoCore) || data != nil {
		t.Fatalf("Render() = %q, %v; want ErrNoCore", data, err)
	}
}

func TestRenderedSafetyRejectsDangerousMutation(t *testing.T) {
	base, err := Render(Desired{
		Secret: "s", ControllerPort: 17889,
		Subscriptions: []Subscription{{ID: "sub_a", URL: "https://a.example", IntervalMinutes: 30}},
		Profiles:      []Profile{{ID: "px_a", Kind: KindSubscription, SubscriptionID: "sub_a", NodeName: "n", ListenPort: 17890}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, mutated := range map[string]string{
		"allow lan":       strings.Replace(string(base), "allow-lan: false", "allow-lan: true", 1),
		"public listener": strings.Replace(string(base), "listen: 127.0.0.1", "listen: 0.0.0.0", 1),
		"tun":             string(base) + "tun:\n  enable: true\n",
		"direct rule":     strings.Replace(string(base), "MATCH,REJECT", "MATCH,DIRECT", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateRenderedConfig([]byte(mutated)); err == nil {
				t.Fatal("dangerous rendered config was accepted")
			}
		})
	}
}
