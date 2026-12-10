package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/egress"
)

const (
	proxyImportTimeout   = 15 * time.Second
	proxyImportBodyLimit = 4 << 20
)

type proxyImportRequest struct {
	Address string `json:"address"`
	Key     string `json:"key"`
}

type proxyEndpoint struct {
	HTTPURL   string `json:"http_url"`
	SOCKS5URL string `json:"socks5_url"`
}

func (h handler) importEgressProxy(w http.ResponseWriter, r *http.Request) {
	var req proxyImportRequest
	if !decodeBody(w, r, &req) {
		return
	}
	result, err := importProxyEgresses(r.Context(), egress.NewClient(nil, proxyImportTimeout), req.Address, req.Key)
	if err != nil {
		// 下游响应体与网络错误一律不直接透出；这里再兜底擦除管理密钥。
		writeError(w, apperr.New(apperr.CodeOf(err), egress.RedactError(err, req.Key)))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func importProxyEgresses(ctx context.Context, client *http.Client, address, key string) (map[string]any, error) {
	base, err := normalizeProxyAddress(address)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(key) == "" {
		return nil, apperr.New(apperr.InvalidRequest, "key: 不能为空")
	}
	var listing struct {
		Egresses []map[string]any `json:"egresses"`
	}
	if err := proxyImportGet(ctx, client, base, key, "/admin/egresses", &listing); err != nil {
		return nil, err
	}
	endpoints := make(map[string]proxyEndpoint, len(listing.Egresses))
	egresses := make([]map[string]any, 0, len(listing.Egresses))
	for _, item := range listing.Egresses {
		id, _ := item["id"].(string)
		if strings.TrimSpace(id) == "" {
			return nil, apperr.New(apperr.EgressUnavailable, "ModelSurge Proxy 返回了无效出口 id")
		}
		var endpoint proxyEndpoint
		path := "/admin/egresses/" + url.PathEscape(id) + "/endpoint?reveal=true"
		if err := proxyImportGet(ctx, client, base, key, path, &endpoint); err != nil {
			return nil, err
		}
		if endpoint.HTTPURL == "" && endpoint.SOCKS5URL == "" {
			return nil, apperr.New(apperr.EgressUnavailable, "ModelSurge Proxy 返回了空 endpoint")
		}
		endpoints[id] = endpoint
		copyItem := make(map[string]any, len(item)+1)
		for field, value := range item {
			copyItem[field] = value
		}
		copyItem["endpoint"] = endpoint
		egresses = append(egresses, copyItem)
	}
	return map[string]any{"egresses": egresses, "endpoints": endpoints}, nil
}

func normalizeProxyAddress(address string) (string, error) {
	address = strings.TrimSpace(address)
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", apperr.New(apperr.InvalidRequest, "address: 必须是无 userinfo、query、fragment 的 http 或 https 地址")
	}
	return strings.TrimRight(address, "/"), nil
}

func proxyImportGet(ctx context.Context, client *http.Client, base, key, path string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return apperr.New(apperr.InvalidRequest, "address: ModelSurge Proxy 地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return apperr.New(apperr.EgressUnavailable, "无法连接 ModelSurge Proxy")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, proxyImportBodyLimit))
		return apperr.New(apperr.InvalidRequest, "ModelSurge Proxy 管理密钥认证失败")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, proxyImportBodyLimit))
		return apperr.New(apperr.EgressUnavailable, fmt.Sprintf("ModelSurge Proxy 返回 HTTP %d", resp.StatusCode))
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, proxyImportBodyLimit))
	if err := decoder.Decode(target); err != nil {
		return apperr.New(apperr.EgressUnavailable, "ModelSurge Proxy 返回了无效 JSON")
	}
	return nil
}
