package proxyplane

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/resolve"
)

func noRetryWait(t *testing.T) {
	t.Helper()
	orig := retryWait
	retryWait = func(int) time.Duration { return 0 }
	t.Cleanup(func() { retryWait = orig })
}

func retryHandler(target resolve.ResolvedTarget) *Handler {
	return NewHandler(testKey, fakeResolver{targets: map[string]resolve.ResolvedTarget{
		"retry-model": target,
	}}, nil)
}

func retryTarget(upstream string, attempts int) resolve.ResolvedTarget {
	return resolve.ResolvedTarget{
		ModelID: "retry-model", Account: "acc", ProviderID: "openai.global.api.standard",
		Protocol: "chat_completions", BaseURL: upstream, NativeModel: "native",
		Headers:          map[string]string{"Authorization": "Bearer upstream"},
		RetryMaxAttempts: attempts,
	}
}

func sendRetryRequest(t *testing.T, h *Handler) *httptest.ResponseRecorder {
	t.Helper()
	return doRequest(t, h, http.MethodPost, "/v1/chat/completions",
		map[string]string{"Authorization": "Bearer " + testKey},
		`{"model":"retry-model","messages":[{"role":"user","content":"hi"}]}`)
}

func TestRetryTransientStatusUntilSuccess(t *testing.T) {
	noRetryWait(t)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"overloaded"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer up.Close()

	rec := sendRetryRequest(t, retryHandler(retryTarget(up.URL, 3)))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"ok":true}` {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("upstream calls=%d, want 3", got)
	}
}

func TestRetryMaxAttempts(t *testing.T) {
	noRetryWait(t)
	for _, tc := range []struct {
		name     string
		attempts int
		want     int32
	}{
		{name: "default three", attempts: 0, want: 3},
		{name: "two total", attempts: 2, want: 2},
		{name: "disabled", attempts: 1, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"error":"busy"}`)
			}))
			defer up.Close()
			rec := sendRetryRequest(t, retryHandler(retryTarget(up.URL, tc.attempts)))
			if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != `{"error":"busy"}` {
				t.Fatalf("final response changed: status=%d body=%s", rec.Code, rec.Body.String())
			}
			if got := calls.Load(); got != tc.want {
				t.Fatalf("upstream calls=%d, want %d", got, tc.want)
			}
		})
	}
}

func TestRetryKimiTokenizationFailedOnly(t *testing.T) {
	noRetryWait(t)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"Invalid request: tokenization failed","type":"invalid_request_error"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer up.Close()
	target := retryTarget(up.URL, 3)
	target.ProviderID = kimiProviderID
	rec := sendRetryRequest(t, retryHandler(target))
	if rec.Code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("tokenization retry status=%d calls=%d", rec.Code, calls.Load())
	}

	var ordinaryCalls atomic.Int32
	ordinary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ordinaryCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"Invalid request: temperature","type":"invalid_request_error"}}`)
	}))
	defer ordinary.Close()
	target.BaseURL = ordinary.URL
	target.RetryMaxAttempts = 4
	rec = sendRetryRequest(t, retryHandler(target))
	if rec.Code != http.StatusBadRequest || ordinaryCalls.Load() != 1 {
		t.Fatalf("ordinary 400 status=%d calls=%d", rec.Code, ordinaryCalls.Load())
	}
	if !strings.Contains(rec.Body.String(), "temperature") {
		t.Fatalf("ordinary 400 body changed: %s", rec.Body.String())
	}
}

func TestRetryConnectionDropBeforeHeaders(t *testing.T) {
	noRetryWait(t)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer up.Close()
	rec := sendRetryRequest(t, retryHandler(retryTarget(up.URL, 3)))
	if rec.Code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("connection retry status=%d calls=%d body=%s", rec.Code, calls.Load(), rec.Body.String())
	}
}

func TestRetryAfterIsCapped(t *testing.T) {
	noRetryWait(t)
	if got := retryDelay(1, "0"); got != 0 {
		t.Fatalf("Retry-After 0 delay=%s", got)
	}
	if got := retryDelay(1, "10"); got != retryAfterCap {
		t.Fatalf("Retry-After 10 delay=%s, want %s", got, retryAfterCap)
	}
}
