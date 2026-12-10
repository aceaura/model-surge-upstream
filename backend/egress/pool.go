package egress

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/kiro"
)

// Egress 是消费方需要的最小出口能力。空 proxyID 表示显式直连。
type Egress interface {
	RoundTripper(proxyID string) (http.RoundTripper, error)
}

type profileLookup func(id string) (Profile, bool)
type profileState func(Profile) error

type entry struct {
	fingerprint string
	profile     Profile
	base        *http.Transport
	rt          http.RoundTripper
}

// Pool 按稳定 profile id 缓存出口 Transport。有效配置变化时替换缓存项，
// 旧项只关闭空闲连接，不中断仍持有旧 RoundTripper 的在途请求。
type Pool struct {
	mu         sync.Mutex
	direct     http.RoundTripper
	directBase *http.Transport
	entries    map[string]*entry
	lookup     profileLookup
	state      profileState
}

// NewPool 创建出口池。lookup 可暂时为 nil，由 Service 初始化后 Configure；
// state 省略时仅做 profile 存在性与配置校验。
func NewPool(lookup func(id string) (Profile, bool), state ...func(Profile) error) *Pool {
	p := &Pool{entries: map[string]*entry{}}
	var check func(Profile) error
	if len(state) > 0 {
		check = state[0]
	}
	p.lookup = lookup
	p.state = check
	return p
}

// Configure 连接 Service 的并发安全快照与核心状态检查。应在服务启动时调用，
// 不应在请求路径反复替换。
func (p *Pool) Configure(lookup func(id string) (Profile, bool), state func(Profile) error) {
	p.mu.Lock()
	p.lookup = lookup
	p.state = state
	p.mu.Unlock()
}

// RoundTripper 返回指定出口的共享 Transport。任何无效或不存在的命名代理都
// 返回 egress_unavailable，绝不回退直连。
func (p *Pool) RoundTripper(proxyID string) (http.RoundTripper, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if proxyID == "" {
		if p.direct == nil {
			base := directTransport()
			p.directBase = base
			p.direct = kiro.NewTransport(base)
		}
		return p.direct, nil
	}
	if p.lookup == nil {
		return nil, unavailable(proxyID, "代理不存在")
	}
	profile, ok := p.lookup(proxyID)
	if !ok {
		return nil, unavailable(proxyID, "代理不存在")
	}

	proxyURL, err := effectiveProxyURL(profile)
	if err != nil {
		return nil, err
	}
	fingerprint := proxyFingerprint(proxyURL)
	if cached := p.entries[proxyID]; cached != nil && cached.fingerprint == fingerprint {
		return cached.rt, nil
	}

	fresh, err := p.newEntry(profile, proxyURL, fingerprint)
	if err != nil {
		return nil, err
	}
	old := p.entries[proxyID]
	p.entries[proxyID] = fresh
	closeEntry(old)
	return fresh.rt, nil
}

// Invalidate 删除并关闭指定出口的空闲连接。空 id 的直连池由进程共享，不随
// 命名代理变更而失效。
func (p *Pool) Invalidate(id string) {
	if id == "" {
		return
	}
	p.mu.Lock()
	old := p.entries[id]
	delete(p.entries, id)
	p.mu.Unlock()
	closeEntry(old)
}

// Close 释放当前全部空闲连接。已取走的 RoundTripper 的在途请求不受影响。
func (p *Pool) Close() {
	p.mu.Lock()
	entries := make([]*entry, 0, len(p.entries)+1)
	for id, cached := range p.entries {
		entries = append(entries, cached)
		delete(p.entries, id)
	}
	if p.direct != nil {
		entries = append(entries, &entry{base: p.directBase, rt: p.direct})
		p.direct = nil
		p.directBase = nil
	}
	p.mu.Unlock()
	for _, cached := range entries {
		closeEntry(cached)
	}
}

func (p *Pool) newEntry(profile Profile, proxyURL *url.URL, fingerprint string) (*entry, error) {
	base := directTransport()
	base.Proxy = http.ProxyURL(proxyURL)
	guarded := &guardedTransport{base: base, profile: cloneProfile(profile), state: p.state}
	return &entry{
		fingerprint: fingerprint,
		profile:     cloneProfile(profile),
		base:        base,
		rt:          kiro.NewTransport(guarded),
	}, nil
}

func directTransport() *http.Transport {
	base := http.DefaultTransport.(*http.Transport).Clone()
	// 直连语义与进程环境无关，尤其不能读取 HTTP(S)_PROXY / ALL_PROXY。
	base.Proxy = nil
	return base
}

func effectiveProxyURL(profile Profile) (*url.URL, error) {
	switch profile.Kind {
	case KindFixed:
		if err := ValidateFixed(profile); err != nil {
			return nil, unavailable(profile.Name, RedactError(err, profile.Password))
		}
		host := strings.TrimPrefix(strings.TrimSuffix(profile.Host, "]"), "[")
		u := &url.URL{
			Scheme: profile.Scheme,
			Host:   net.JoinHostPort(host, strconv.Itoa(profile.Port)),
		}
		if profile.Username != "" {
			u.User = url.UserPassword(profile.Username, profile.Password)
		}
		return u, nil
	case KindSubscription:
		if profile.ListenPort < 1 || profile.ListenPort > 65535 {
			return nil, unavailable(profile.Name, "入站监听端口无效")
		}
		return &url.URL{
			Scheme: "http",
			Host:   net.JoinHostPort("127.0.0.1", strconv.Itoa(profile.ListenPort)),
		}, nil
	default:
		return nil, unavailable(profile.Name, "代理类型无效")
	}
}

func proxyFingerprint(u *url.URL) string {
	sum := sha256.Sum256([]byte(u.String()))
	return hex.EncodeToString(sum[:])
}

func unavailable(name, reason string) error {
	if strings.TrimSpace(name) == "" {
		name = "<unknown>"
	}
	return apperr.New(apperr.EgressUnavailable,
		fmt.Sprintf("出口代理 %s 不可用: %s", name, reason))
}

type guardedTransport struct {
	base    http.RoundTripper
	profile Profile
	state   profileState
}

func (t *guardedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.state != nil {
		if err := t.state(cloneProfile(t.profile)); err != nil {
			return nil, unavailable(t.profile.Name, RedactError(err, t.profile.Password))
		}
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, t.networkError(err)
	}
	// 普通 HTTP 转发时，407 是代理响应而不是 Transport error；与 CONNECT 和
	// SOCKS 认证失败统一映射为出口错误，并避免调用方误当成上游响应。
	if resp.StatusCode == http.StatusProxyAuthRequired {
		_ = resp.Body.Close()
		return nil, t.networkError(errors.New("代理认证失败 (HTTP 407)"))
	}
	return resp, nil
}

func (t *guardedTransport) networkError(err error) error {
	message := RedactError(err, t.profile.Password)
	return apperr.New(apperr.UpstreamUnavailable,
		fmt.Sprintf("出口代理 %s: %s", t.profile.Name, message))
}

func closeEntry(cached *entry) {
	if cached == nil {
		return
	}
	if closer, ok := cached.rt.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	} else if cached.base != nil {
		cached.base.CloseIdleConnections()
	}
}

// NewClient 为一次调用固定出口与超时。nil rt 也使用禁环境代理的直连，避免
// http.DefaultTransport 隐式恢复环境代理语义。
func NewClient(rt http.RoundTripper, timeout time.Duration) *http.Client {
	if rt == nil {
		rt = kiro.NewTransport(directTransport())
	}
	return &http.Client{Transport: rt, Timeout: timeout}
}
