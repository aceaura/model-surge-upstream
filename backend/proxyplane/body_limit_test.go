package proxyplane

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/provider"
	"github.com/aceaura/model-surge-upstream/backend/resolve"
	"github.com/aceaura/model-surge-upstream/backend/ringlog"
)

type bodyLimitResolver struct {
	targets map[string]resolve.ResolvedTarget
	calls   atomic.Int32
}

func (r *bodyLimitResolver) Resolve(_ context.Context, id string) (resolve.ResolvedTarget, error) {
	r.calls.Add(1)
	t, ok := r.targets[id]
	if !ok {
		return resolve.ResolvedTarget{}, apperr.New(apperr.NotFound, "model not found")
	}
	return t, nil
}

func (r *bodyLimitResolver) List(context.Context) ([]resolve.Listing, error) { return nil, nil }

type bodyLimitUpstream struct {
	mu     sync.Mutex
	calls  int
	bodies [][]byte
}

func (u *bodyLimitUpstream) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 0)
		tmp := make([]byte, 1<<20)
		for {
			n, err := r.Body.Read(tmp)
			buf = append(buf, tmp[:n]...)
			if err != nil {
				break
			}
		}
		u.mu.Lock()
		u.calls++
		u.bodies = append(u.bodies, buf)
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
}

func (u *bodyLimitUpstream) last() (int, []byte) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.bodies) == 0 {
		return u.calls, nil
	}
	return u.calls, u.bodies[len(u.bodies)-1]
}

func newBodyLimitFixture(t *testing.T) (*Handler, *bodyLimitResolver, *bodyLimitUpstream) {
	t.Helper()
	up := &bodyLimitUpstream{}
	srv := httptest.NewServer(up.handler())
	t.Cleanup(srv.Close)
	res := &bodyLimitResolver{targets: map[string]resolve.ResolvedTarget{
		"alias-oai": {
			ModelID: "alias-oai", Account: "acc-oai", ProviderID: "openai.global.api.standard",
			Protocol: provider.ProtocolChatCompletions, BaseURL: srv.URL, NativeModel: "native-oai",
		},
		"alias-ant": {
			ModelID: "alias-ant", Account: "acc-ant", ProviderID: "anthropic.global.api.standard",
			Protocol: provider.ProtocolAnthropic, BaseURL: srv.URL, NativeModel: "native-ant",
		},
		"alias-gem": {
			ModelID: "alias-gem", Account: "acc-gem", ProviderID: "gemini.global.api.standard",
			Protocol: provider.ProtocolGemini, BaseURL: srv.URL, NativeModel: "native-gem",
		},
	}}
	return NewHandler(testKey, res, nil), res, up
}

func makeLargeJSON(padBytes int, model, kind string) string {
	pad := strings.Repeat("x", padBytes)
	switch kind {
	case "gemini":
		return `{"contents":[{"role":"user","parts":[{"text":"` + pad + `"}]}]}`
	default:
		return `{"model":"` + model + `","stream":false,"messages":[{"role":"user","content":"` + pad + `"}]}`
	}
}

func hasRejectWarn(since int64, substr string) bool {
	for _, e := range ringlog.Since(since) {
		if e.Source == "proxy" && e.Level == ringlog.LevelWarn && strings.Contains(e.Msg, substr) {
			return true
		}
	}
	return false
}

// 回归：compact 后 19 张截图类请求（~33 MiB）超过旧 32 MiB 上限，
// 在 128 MiB 上限下必须完整透传，不能被截断成 400 invalid_json。
func TestBodyLimitAllows33MiBRequests(t *testing.T) {
	if bodyLimit != 128<<20 {
		t.Fatalf("bodyLimit = %d, want %d (128 MiB)", bodyLimit, 128<<20)
	}
	h, _, up := newBodyLimitFixture(t)
	padLen := 33 << 20

	cases := []struct {
		name string
		path string
		body string
	}{
		{
			name: "openai_chat_completions",
			path: "/v1/chat/completions",
			body: makeLargeJSON(padLen, "alias-oai", "chat"),
		},
		{
			name: "anthropic_messages",
			path: "/v1/messages",
			body: makeLargeJSON(padLen, "alias-ant", "chat"),
		},
		{
			name: "gemini_generate",
			path: "/v1beta/models/alias-gem:generateContent",
			body: makeLargeJSON(padLen, "alias-gem", "gemini"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeCalls, _ := up.last()
			rec := doRequest(t, h, http.MethodPost, tc.path,
				map[string]string{"Authorization": "Bearer " + testKey}, tc.body)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%.200s", rec.Code, rec.Body.String())
			}
			calls, got := up.last()
			if calls != beforeCalls+1 {
				t.Fatalf("upstream calls = %d, want %d", calls, beforeCalls+1)
			}
			if len(got) <= padLen {
				t.Fatalf("upstream received body too small: %d bytes", len(got))
			}
			var obj map[string]any
			if err := json.Unmarshal(got, &obj); err != nil {
				t.Fatalf("upstream body not valid JSON (truncated?): %v", err)
			}
			if tc.name == "gemini_generate" {
				contents := obj["contents"].([]any)
				text := contents[0].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"].(string)
				if len(text) != padLen {
					t.Fatalf("gemini text len = %d, want %d", len(text), padLen)
				}
			} else {
				msgs := obj["messages"].([]any)
				content := msgs[0].(map[string]any)["content"].(string)
				if len(content) != padLen {
					t.Fatalf("message content len = %d, want %d", len(content), padLen)
				}
				if obj["model"] != "native-oai" && obj["model"] != "native-ant" {
					t.Fatalf("model was not rewritten to native: %v", obj["model"])
				}
			}
		})
	}
}

// 超过 128 MiB 上限时必须显式返回 413 与 request_too_large（不是 invalid_json），
// 并写入 warn 日志；OpenAI/Anthropic 在 Resolve 之前拒绝，三族均不触达上游。
func TestBodyLimitRejectsOversizedWith413AndLogs(t *testing.T) {
	h, res, up := newBodyLimitFixture(t)

	cases := []struct {
		name string
		path string
		body string
	}{
		{
			name: "openai",
			path: "/v1/chat/completions",
			// 语法上完全合法的 JSON，仅体积超限——专门验证不再伪装成 invalid_json。
			body: makeLargeJSON(bodyLimit+1024, "alias-oai", "chat"),
		},
		{
			name: "anthropic",
			path: "/v1/messages",
			body: makeLargeJSON(bodyLimit+1024, "alias-ant", "chat"),
		},
		{
			name: "gemini",
			path: "/v1beta/models/alias-gem:generateContent",
			body: makeLargeJSON(bodyLimit+1024, "alias-gem", "gemini"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeLog := ringlog.LastSeq()
			beforeResolve := res.calls.Load()
			beforeUp, _ := up.last()

			rec := doRequest(t, h, http.MethodPost, tc.path,
				map[string]string{"Authorization": "Bearer " + testKey}, tc.body)

			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413; body=%.300s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "invalid_json") || strings.Contains(rec.Body.String(), "not valid json") {
				t.Fatalf("oversized body misreported as invalid_json: %s", rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "128 MiB") {
				t.Fatalf("error message missing 128 MiB limit: %s", rec.Body.String())
			}

			var payload map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("error body is not JSON: %v", err)
			}
			errObj := payload["error"].(map[string]any)
			switch tc.name {
			case "openai":
				if errObj["code"] != string(apperr.RequestTooLarge) || errObj["type"] != "invalid_request_error" {
					t.Fatalf("openai error shape = %v", errObj)
				}
			case "anthropic":
				if payload["type"] != "error" || errObj["type"] != "invalid_request_error" {
					t.Fatalf("anthropic error shape = %v", payload)
				}
			case "gemini":
				if errObj["code"] != float64(http.StatusRequestEntityTooLarge) || errObj["status"] != "INVALID_ARGUMENT" {
					t.Fatalf("gemini error shape = %v", errObj)
				}
			}

			if tc.name != "gemini" && res.calls.Load() != beforeResolve {
				t.Fatalf("resolver was called for oversized %s request (want rejected before Resolve)", tc.name)
			}
			if afterUp, _ := up.last(); afterUp != beforeUp {
				t.Fatalf("oversized request reached upstream: calls %d -> %d", beforeUp, afterUp)
			}
			if !hasRejectWarn(beforeLog, "request body exceeds 128 MiB limit") {
				t.Fatal("oversized rejection was not written to proxy warn ringlog")
			}
		})
	}
}

// 未超限但语法确实损坏的请求仍返回 400 invalid_json，并记录带底层 err 与字节数的 warn 日志。
func TestBodyLimitInvalidJSONStill400AndLogged(t *testing.T) {
	h, res, up := newBodyLimitFixture(t)
	body := `{"model":"alias-oai","messages":[]} trailing-garbage`
	beforeLog := ringlog.LastSeq()

	rec := doRequest(t, h, http.MethodPost, "/v1/chat/completions",
		map[string]string{"Authorization": "Bearer " + testKey}, body)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error.Code != string(apperr.InvalidJSON) {
		t.Fatalf("code = %q, want invalid_json", payload.Error.Code)
	}
	if res.calls.Load() != 0 {
		t.Fatal("resolver called for malformed JSON")
	}
	if calls, _ := up.last(); calls != 0 {
		t.Fatal("malformed JSON reached upstream")
	}
	if !hasRejectWarn(beforeLog, "invalid JSON body (bytes=") {
		t.Fatal("invalid JSON rejection was not written to proxy warn ringlog")
	}
	for _, e := range ringlog.Since(beforeLog) {
		if strings.Contains(e.Msg, "invalid JSON body") && strings.Contains(e.Msg, fmt.Sprintf("bytes=%d", len(body))) {
			return
		}
	}
	t.Fatalf("invalid JSON warn log missing exact byte count %d: %+v", len(body), ringlog.Since(beforeLog))
}
