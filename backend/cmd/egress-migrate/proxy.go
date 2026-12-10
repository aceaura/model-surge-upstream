package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/egress"
)

const proxyResponseLimit = 4 << 20

type proxySubscription struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	URL             string `json:"-"`
	AutoUpdate      bool   `json:"auto_update"`
	IntervalMinutes int    `json:"interval_minutes"`
}

type proxyEgress struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	SubscriptionID string `json:"subscription_id"`
	NodeName       string `json:"node_name"`
}

type proxyClient struct {
	base string
	key  string
	http *http.Client
}

func newProxyClient(address, key string) (*proxyClient, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("proxy URL must be an http(s) URL without userinfo, query, or fragment")
	}
	return &proxyClient{
		base: strings.TrimRight(strings.TrimSpace(address), "/"), key: key,
		http: egress.NewClient(nil, 30*time.Second),
	}, nil
}

func (c *proxyClient) listSubscriptions(ctx context.Context) ([]proxySubscription, error) {
	var response struct {
		Subscriptions []proxySubscription `json:"subscriptions"`
	}
	if err := c.do(ctx, http.MethodGet, "/admin/subscriptions", nil, &response); err != nil {
		return nil, err
	}
	return response.Subscriptions, nil
}

func (c *proxyClient) listEgresses(ctx context.Context) ([]proxyEgress, error) {
	var response struct {
		Egresses []proxyEgress `json:"egresses"`
	}
	if err := c.do(ctx, http.MethodGet, "/admin/egresses", nil, &response); err != nil {
		return nil, err
	}
	return response.Egresses, nil
}

func (c *proxyClient) createSubscription(ctx context.Context, input proxySubscription) (proxySubscription, error) {
	body := map[string]any{
		"name": input.Name, "url": input.URL,
		"auto_update": input.AutoUpdate, "interval_minutes": input.IntervalMinutes,
	}
	var response struct {
		Subscription proxySubscription `json:"subscription"`
	}
	if err := c.do(ctx, http.MethodPost, "/admin/subscriptions", body, &response); err != nil {
		return proxySubscription{}, err
	}
	if response.Subscription.ID == "" {
		return proxySubscription{}, fmt.Errorf("ModelSurge Proxy returned an empty subscription id")
	}
	return response.Subscription, nil
}

func (c *proxyClient) createEgress(ctx context.Context, name, subscriptionID, nodeName string) (proxyEgress, error) {
	body := map[string]string{"name": name, "subscription_id": subscriptionID, "node_name": nodeName}
	var response struct {
		Egress proxyEgress `json:"egress"`
	}
	if err := c.do(ctx, http.MethodPost, "/admin/egresses", body, &response); err != nil {
		return proxyEgress{}, err
	}
	if response.Egress.ID == "" {
		return proxyEgress{}, fmt.Errorf("ModelSurge Proxy returned an empty egress id")
	}
	return response.Egress, nil
}

func (c *proxyClient) endpoint(ctx context.Context, id string) (string, error) {
	var response struct {
		SOCKS5URL string `json:"socks5_url"`
	}
	path := "/admin/egresses/" + url.PathEscape(id) + "/endpoint?reveal=true"
	if err := c.do(ctx, http.MethodGet, path, nil, &response); err != nil {
		return "", err
	}
	if response.SOCKS5URL == "" {
		return "", fmt.Errorf("ModelSurge Proxy returned an empty SOCKS5 endpoint")
	}
	return response.SOCKS5URL, nil
}

func (c *proxyClient) do(ctx context.Context, method, path string, body any, target any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode ModelSurge Proxy request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return fmt.Errorf("construct ModelSurge Proxy request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("ModelSurge Proxy %s %s is unreachable", method, path)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, proxyResponseLimit))
		return fmt.Errorf("ModelSurge Proxy %s %s returned HTTP %d", method, path, resp.StatusCode)
	}
	if target == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, proxyResponseLimit))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, proxyResponseLimit)).Decode(target); err != nil {
		return fmt.Errorf("ModelSurge Proxy %s %s returned invalid JSON", method, path)
	}
	return nil
}
