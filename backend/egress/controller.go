package egress

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

const controllerResponseLimit = 32 << 20

// ProviderNode 是控制器节点中可暴露给管理面的安全子集。
type ProviderNode struct {
	Name      string
	Type      string
	LatencyMS *int
	Timeout   bool
}

// ProviderInfo 不包含节点服务器地址、端口或凭据。
type ProviderInfo struct {
	Name      string
	Type      string
	UpdatedAt time.Time
	Nodes     []ProviderNode
}

// ProxyInfo 是代理组当前选择的安全子集。
type ProxyInfo struct {
	Name string
	Type string
	Now  string
}

// Controller 只访问回环控制器，且显式忽略进程环境代理。
type Controller struct {
	baseURL string
	secret  string
	client  *http.Client
}

func NewController(port int, secret string) *Controller {
	return newController("http://127.0.0.1:"+strconv.Itoa(port), secret)
}

func newController(baseURL, secret string) *Controller {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Controller{
		baseURL: strings.TrimRight(baseURL, "/"),
		secret:  secret,
		client: &http.Client{
			Transport: transport,
			Timeout:   10 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *Controller) Version(ctx context.Context) (string, error) {
	var response struct {
		Version string `json:"version"`
	}
	if err := c.do(ctx, http.MethodGet, "/version", nil, "version", &response); err != nil {
		return "", err
	}
	if strings.TrimSpace(response.Version) == "" {
		return "", apperr.New(apperr.UpstreamUnavailable, "mihomo version: empty version")
	}
	return response.Version, nil
}

func (c *Controller) Reload(ctx context.Context, path string) error {
	body := struct {
		Path string `json:"path"`
	}{Path: path}
	return c.do(ctx, http.MethodPut, "/configs?force=true", body, "reload", nil)
}

func (c *Controller) Providers(ctx context.Context) (map[string]ProviderInfo, error) {
	var response struct {
		Providers map[string]providerResponse `json:"providers"`
	}
	if err := c.do(ctx, http.MethodGet, "/providers/proxies", nil, "providers", &response); err != nil {
		return nil, err
	}
	result := make(map[string]ProviderInfo, len(response.Providers))
	for name, provider := range response.Providers {
		result[name] = provider.info(name)
	}
	return result, nil
}

func (c *Controller) Provider(ctx context.Context, name string) (ProviderInfo, error) {
	var response providerResponse
	path := "/providers/proxies/" + url.PathEscape(name)
	if err := c.do(ctx, http.MethodGet, path, nil, "provider", &response); err != nil {
		return ProviderInfo{}, err
	}
	return response.info(name), nil
}

func (c *Controller) UpdateProvider(ctx context.Context, name string) error {
	path := "/providers/proxies/" + url.PathEscape(name)
	return c.do(ctx, http.MethodPut, path, nil, "update provider", nil)
}

func (c *Controller) Proxy(ctx context.Context, name string) (ProxyInfo, error) {
	var response struct {
		Name string `json:"name"`
		Type string `json:"type"`
		Now  string `json:"now"`
	}
	path := "/proxies/" + url.PathEscape(name)
	if err := c.do(ctx, http.MethodGet, path, nil, "proxy", &response); err != nil {
		return ProxyInfo{}, err
	}
	return ProxyInfo{Name: response.Name, Type: response.Type, Now: response.Now}, nil
}

func (c *Controller) Select(ctx context.Context, name, node string) error {
	body := struct {
		Name string `json:"name"`
	}{Name: node}
	path := "/proxies/" + url.PathEscape(name)
	return c.do(ctx, http.MethodPut, path, body, "select proxy", nil)
}

func (c *Controller) Delay(ctx context.Context, provider, name, testURL string, timeout time.Duration) (int, error) {
	if timeout <= 0 {
		return 0, apperr.New(apperr.InvalidRequest, "delay timeout must be positive")
	}
	milliseconds := timeout.Milliseconds()
	if milliseconds < 1 {
		milliseconds = 1
	}
	query := url.Values{}
	query.Set("url", testURL)
	query.Set("timeout", strconv.FormatInt(milliseconds, 10))
	path := "/providers/proxies/" + url.PathEscape(provider) + "/" + url.PathEscape(provider+"|"+name) + "/healthcheck?" + query.Encode()
	var response struct {
		Delay int `json:"delay"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, "delay", &response); err != nil {
		return 0, err
	}
	return response.Delay, nil
}

type providerResponse struct {
	Type      string `json:"type"`
	UpdatedAt string `json:"updatedAt"`
	Proxies   []struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		History []struct {
			Delay int `json:"delay"`
		} `json:"history"`
	} `json:"proxies"`
}

func (p providerResponse) info(providerName string) ProviderInfo {
	info := ProviderInfo{Name: providerName, Type: p.Type, Nodes: make([]ProviderNode, 0, len(p.Proxies))}
	if p.UpdatedAt != "" {
		info.UpdatedAt, _ = time.Parse(time.RFC3339Nano, p.UpdatedAt)
	}
	prefix := providerName + "|"
	for _, node := range p.Proxies {
		view := ProviderNode{Name: strings.TrimPrefix(node.Name, prefix), Type: node.Type}
		if len(node.History) > 0 {
			delay := node.History[len(node.History)-1].Delay
			view.LatencyMS = &delay
			view.Timeout = delay <= 0
		}
		info.Nodes = append(info.Nodes, view)
	}
	return info
}

var upstreamStatusPattern = regexp.MustCompile(`\b([1-5][0-9]{2}) [A-Z]`)

func safeUpstreamStatus(body []byte) string {
	var response struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return ""
	}
	match := upstreamStatusPattern.FindStringSubmatch(response.Message)
	if len(match) != 2 {
		return ""
	}
	return "; upstream HTTP " + match[1]
}

func (c *Controller) do(ctx context.Context, method, path string, body any, operation string, result any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return apperr.Wrap(apperr.InvalidRequest, "mihomo "+operation+": encode request", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return apperr.New(apperr.UpstreamUnavailable, "mihomo "+operation+": invalid request")
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		message := RedactError(err, c.secret)
		return apperr.New(apperr.UpstreamUnavailable, "mihomo "+operation+": "+message)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 错误体可能回显节点服务器及凭据，只提取纯数字上游状态，绝不引用原文。
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		upstreamStatus := ""
		if operation == "update provider" {
			upstreamStatus = safeUpstreamStatus(body)
		}
		return apperr.New(apperr.UpstreamUnavailable,
			fmt.Sprintf("mihomo %s: HTTP %d%s", operation, resp.StatusCode, upstreamStatus))
	}
	if result == nil || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, controllerResponseLimit))
	if err := decoder.Decode(result); err != nil {
		return apperr.New(apperr.UpstreamUnavailable, "mihomo "+operation+": invalid JSON response")
	}
	return nil
}
