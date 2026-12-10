package egress

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrNoCore 表示 Desired 中没有订阅，核心应保持停止。
var ErrNoCore = errors.New("egress: no subscriptions; mihomo core not needed")

// Desired 是一份完整的核心配置输入。Secret 由 Core 在每次进程启动时生成；
// 单独调用 Render 的调用方需显式提供。
type Desired struct {
	Secret         string
	ControllerPort int
	Subscriptions  []Subscription
	Profiles       []Profile
}

type renderDocument struct {
	Mode               string                    `yaml:"mode"`
	LogLevel           string                    `yaml:"log-level"`
	AllowLAN           bool                      `yaml:"allow-lan"`
	BindAddress        string                    `yaml:"bind-address"`
	IPv6               bool                      `yaml:"ipv6"`
	ExternalController string                    `yaml:"external-controller"`
	Secret             string                    `yaml:"secret"`
	Profile            renderProfile             `yaml:"profile"`
	ProxyProviders     map[string]renderProvider `yaml:"proxy-providers"`
	ProxyGroups        []renderProxyGroup        `yaml:"proxy-groups"`
	Listeners          []renderListener          `yaml:"listeners"`
	Rules              []string                  `yaml:"rules"`
}

type renderProfile struct {
	StoreSelected bool `yaml:"store-selected"`
	StoreFakeIP   bool `yaml:"store-fake-ip"`
}

type renderProvider struct {
	Type        string              `yaml:"type"`
	URL         string              `yaml:"url"`
	Path        string              `yaml:"path"`
	Interval    int                 `yaml:"interval"`
	Proxy       string              `yaml:"proxy"`
	SizeLimit   int                 `yaml:"size-limit"`
	Header      map[string][]string `yaml:"header"`
	Override    renderOverride      `yaml:"override"`
	HealthCheck renderHealthCheck   `yaml:"health-check"`
}

type renderOverride struct {
	AdditionalPrefix string `yaml:"additional-prefix"`
}

type renderHealthCheck struct {
	Enable bool `yaml:"enable"`
}

type renderProxyGroup struct {
	Name            string   `yaml:"name"`
	Type            string   `yaml:"type"`
	Proxies         []string `yaml:"proxies"`
	Use             []string `yaml:"use"`
	DefaultSelected string   `yaml:"default-selected"`
	EmptyFallback   string   `yaml:"empty-fallback"`
}

type renderListener struct {
	Name   string `yaml:"name"`
	Type   string `yaml:"type"`
	Listen string `yaml:"listen"`
	Port   int    `yaml:"port"`
	Proxy  string `yaml:"proxy"`
}

// Render 生成完整且确定性的 Mihomo 配置。固定代理不经过核心，因而不会出现在结果中。
func Render(d Desired) ([]byte, error) {
	if len(d.Subscriptions) == 0 {
		return nil, ErrNoCore
	}
	if d.ControllerPort < 1 || d.ControllerPort > 65535 {
		return nil, fmt.Errorf("egress: invalid controller port %d", d.ControllerPort)
	}
	if d.Secret == "" {
		return nil, errors.New("egress: controller secret is empty")
	}

	doc := renderDocument{
		Mode:               "rule",
		LogLevel:           "warning",
		AllowLAN:           false,
		BindAddress:        "127.0.0.1",
		IPv6:               true,
		ExternalController: net.JoinHostPort("127.0.0.1", strconv.Itoa(d.ControllerPort)),
		Secret:             d.Secret,
		Profile:            renderProfile{StoreSelected: false, StoreFakeIP: false},
		ProxyProviders:     make(map[string]renderProvider, len(d.Subscriptions)),
		Rules:              []string{"MATCH,REJECT"},
	}
	subscriptions := make(map[string]struct{}, len(d.Subscriptions))
	for _, sub := range d.Subscriptions {
		if err := validRenderID(sub.ID); err != nil {
			return nil, fmt.Errorf("egress: subscription id: %w", err)
		}
		if _, exists := subscriptions[sub.ID]; exists {
			return nil, fmt.Errorf("egress: duplicate subscription %s", sub.ID)
		}
		subscriptions[sub.ID] = struct{}{}
		interval := 0
		if sub.AutoUpdate {
			interval = sub.IntervalMinutes * 60
		}
		doc.ProxyProviders[sub.ID] = renderProvider{
			Type:        "http",
			URL:         sub.URL,
			Path:        "./providers/" + sub.ID + ".yaml",
			Interval:    interval,
			Proxy:       "DIRECT",
			SizeLimit:   10 * 1024 * 1024,
			Header:      map[string][]string{"User-Agent": {"mihomo/1.19.34"}},
			Override:    renderOverride{AdditionalPrefix: sub.ID + "|"},
			HealthCheck: renderHealthCheck{Enable: false},
		}
	}

	profiles := append([]Profile(nil), d.Profiles...)
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].ID < profiles[j].ID })
	ports := make(map[int]string)
	for _, p := range profiles {
		if p.Kind != KindSubscription {
			continue
		}
		if err := validRenderID(p.ID); err != nil {
			return nil, fmt.Errorf("egress: profile id: %w", err)
		}
		if _, ok := subscriptions[p.SubscriptionID]; !ok {
			return nil, fmt.Errorf("egress: profile %s references missing subscription", p.ID)
		}
		if p.NodeName == "" {
			return nil, fmt.Errorf("egress: profile %s has empty node name", p.ID)
		}
		if p.ListenPort < 1 || p.ListenPort > 65535 {
			return nil, fmt.Errorf("egress: profile %s has invalid listen port", p.ID)
		}
		if previous, exists := ports[p.ListenPort]; exists {
			return nil, fmt.Errorf("egress: profiles %s and %s share listen port %d", previous, p.ID, p.ListenPort)
		}
		ports[p.ListenPort] = p.ID
		fullNodeName := p.SubscriptionID + "|" + p.NodeName
		doc.ProxyGroups = append(doc.ProxyGroups, renderProxyGroup{
			Name: p.ID, Type: "select", Proxies: []string{"REJECT"},
			Use: []string{p.SubscriptionID}, DefaultSelected: fullNodeName, EmptyFallback: "REJECT",
		})
		doc.Listeners = append(doc.Listeners, renderListener{
			Name: p.ID, Type: "mixed", Listen: "127.0.0.1", Port: p.ListenPort, Proxy: p.ID,
		})
	}
	// yaml.v3 对 map key 排序；空列表仍显式输出，保证重载时旧组与旧入站被清除。
	if doc.ProxyGroups == nil {
		doc.ProxyGroups = []renderProxyGroup{}
	}
	if doc.Listeners == nil {
		doc.Listeners = []renderListener{}
	}

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, fmt.Errorf("egress: encode mihomo config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("egress: finish mihomo config: %w", err)
	}
	if err := validateRenderedConfig(out.Bytes()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func validRenderID(id string) error {
	if id == "" || strings.ContainsAny(id, "/\\?#@") || strings.ContainsAny(id, " \t\r\n") {
		return errors.New("must be non-empty and contain no whitespace or URL/path separators")
	}
	return nil
}

// validateRenderedConfig 是生成结果的安全边界，也单独供变异测试注入危险配置。
func validateRenderedConfig(data []byte) error {
	var top map[string]any
	if err := yaml.Unmarshal(data, &top); err != nil {
		return fmt.Errorf("egress: decode rendered config: %w", err)
	}
	for _, key := range []string{"tun", "dns", "port", "socks-port", "mixed-port", "external-ui"} {
		if _, found := top[key]; found {
			return fmt.Errorf("egress: rendered config contains forbidden key %s", key)
		}
	}
	var doc struct {
		AllowLAN           bool             `yaml:"allow-lan"`
		BindAddress        string           `yaml:"bind-address"`
		ExternalController string           `yaml:"external-controller"`
		Listeners          []renderListener `yaml:"listeners"`
		Rules              []string         `yaml:"rules"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("egress: decode rendered safety fields: %w", err)
	}
	if doc.AllowLAN {
		return errors.New("egress: rendered config enables allow-lan")
	}
	if doc.BindAddress != "127.0.0.1" {
		return errors.New("egress: rendered bind-address is not loopback")
	}
	host, _, err := net.SplitHostPort(doc.ExternalController)
	if err != nil || host != "127.0.0.1" {
		return errors.New("egress: rendered external-controller is not loopback")
	}
	for _, listener := range doc.Listeners {
		if listener.Listen != "127.0.0.1" {
			return fmt.Errorf("egress: listener %s is not loopback", listener.Name)
		}
	}
	if len(doc.Rules) != 1 || doc.Rules[0] != "MATCH,REJECT" {
		return errors.New("egress: rendered rules must end with only MATCH,REJECT")
	}
	return nil
}
