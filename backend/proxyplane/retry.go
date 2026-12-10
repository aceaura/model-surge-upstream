package proxyplane

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/resolve"
	"github.com/aceaura/model-surge-upstream/backend/ringlog"
)

const (
	kimiProviderID            = "kimi.global.subscribe.coding"
	kimiTokenizationFailedMsg = "Invalid request: tokenization failed"
	retryAfterCap             = 2 * time.Second
)

// retryWait 是第 retry 次重试前的退避（retry 从 1 起）。测试替换以缩短等待。
var retryWait = func(retry int) time.Duration {
	base := 500 * time.Millisecond
	if retry > 1 {
		base = 1500 * time.Millisecond
	}
	// ±20% 抖动，避免多个客户端在上游恢复时同步打回。
	delta := base / 5
	return base - delta + time.Duration(rand.Int64N(int64(2*delta)+1))
}

// doWithRetry 只重试尚未向客户端下发任何字节的尝试。每次复用同一份已编码
// 请求体重建 http.Request；客户端取消后立刻停止，不在后台继续打上游。
func (h *Handler) doWithRetry(
	first *http.Request,
	build func(map[string]string) (*http.Request, error),
	target resolve.ResolvedTarget,
) (*http.Response, error) {
	client, err := h.clientFor(target)
	if err != nil {
		return nil, err
	}
	ctx := first.Context()
	attempts := target.RetryAttempts()
	up := first
	for attempt := 1; ; attempt++ {
		resp, err := client.Do(up)
		if err != nil {
			if attempt >= attempts || !retryableTransportError(ctx, err) {
				return nil, err
			}
			wait := retryWait(attempt)
			ringlog.Push(ringlog.LevelWarn, "proxy", fmt.Sprintf(
				"↻ retry model=%s account=%s attempt=%d/%d after=%s transport_error=%v",
				target.ModelID, target.Account, attempt+1, attempts, wait, err))
			if !waitForRetry(ctx, wait) {
				return nil, ctx.Err()
			}
			up, err = build(target.Headers)
			if err != nil {
				return nil, err
			}
			continue
		}

		retry := retryableResponse(resp, target.ProviderID)
		if attempt >= attempts || !retry {
			return resp, nil
		}
		wait := retryDelay(attempt, resp.Header.Get("Retry-After"))
		ringlog.Push(ringlog.LevelWarn, "proxy", fmt.Sprintf(
			"↻ retry model=%s account=%s attempt=%d/%d after=%s status=%d",
			target.ModelID, target.Account, attempt+1, attempts, wait, resp.StatusCode))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if !waitForRetry(ctx, wait) {
			return nil, ctx.Err()
		}
		up, err = build(target.Headers)
		if err != nil {
			return nil, err
		}
	}
}

// retryableTransportError 排除客户端取消、请求校验与确定性 TLS/DNS 错误；
// 其余响应头前的连接/超时失败按瞬时故障重试。
func retryableTransportError(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil || apperr.Is(err, apperr.InvalidRequest) || apperr.Is(err, apperr.EgressUnavailable) {
		return false
	}
	var verify *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var record tls.RecordHeaderError
	if errors.As(err, &verify) || errors.As(err, &authority) || errors.As(err, &hostname) ||
		errors.As(err, &invalid) || errors.As(err, &record) {
		return false
	}
	var dns *net.DNSError
	return !errors.As(err, &dns) || !dns.IsNotFound
}

func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusInternalServerError ||
		status == http.StatusBadGateway || status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout
}

// retryableResponse 识别可重试状态码。kimi 的 tokenization 400 需要读错误体
// 精确匹配；读到的字节拼回 body，保证最终响应仍原样透传。
func retryableResponse(resp *http.Response, providerID string) bool {
	if retryableStatus(resp.StatusCode) {
		return true
	}
	if resp.StatusCode != http.StatusBadRequest || providerID != kimiProviderID {
		return false
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(data), resp.Body))
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return false
	}
	return strings.TrimSpace(payload.Error.Message) == kimiTokenizationFailedMsg
}

func retryDelay(retry int, retryAfter string) time.Duration {
	if raw := strings.TrimSpace(retryAfter); raw != "" {
		if seconds, err := strconv.Atoi(raw); err == nil {
			if seconds <= 0 {
				return 0
			}
			return min(time.Duration(seconds)*time.Second, retryAfterCap)
		}
		if at, err := http.ParseTime(raw); err == nil {
			return min(max(time.Until(at), 0), retryAfterCap)
		}
	}
	return retryWait(retry)
}

func waitForRetry(ctx context.Context, wait time.Duration) bool {
	if wait <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
