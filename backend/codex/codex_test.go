package codex

import (
	"regexp"
	"strings"
	"testing"
)

func TestShapeBodyForcesContract(t *testing.T) {
	body := map[string]any{
		"model":       "gpt-5-codex",
		"store":       true,
		"stream":      false,
		"temperature": 0.9,
		"top_p":       0.8,
		// overrides 里塞 true 也得被压掉:约束最后应用。
		"max_output_tokens": 4096,
	}
	out := ShapeBody(body, "gpt-5-codex")
	if out["store"] != false {
		t.Errorf("store = %v, want forced false", out["store"])
	}
	if out["stream"] != true {
		t.Errorf("stream = %v, want forced true", out["stream"])
	}
	for _, f := range droppedFields {
		if _, ok := out[f]; ok {
			t.Errorf("%s should be stripped", f)
		}
	}
	inst, _ := out["instructions"].(string)
	if inst == "" {
		t.Error("instructions should be injected when absent")
	}
}

func TestShapeBodyStringInputNormalizedToList(t *testing.T) {
	out := ShapeBody(map[string]any{"input": "ping"}, "gpt-5-codex")
	items, ok := out["input"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("input = %v, want single-item list", out["input"])
	}
	msg, _ := items[0].(map[string]any)
	if msg["type"] != "message" || msg["role"] != "user" {
		t.Errorf("item = %v, want user message", msg)
	}
	content, _ := msg["content"].([]any)
	first, _ := content[0].(map[string]any)
	if first["type"] != "input_text" || first["text"] != "ping" {
		t.Errorf("content = %v, want input_text carrying the original string", content)
	}

	// 已是列表的客户端输入原样保留。
	list := []any{map[string]any{"type": "message", "role": "user"}}
	out = ShapeBody(map[string]any{"input": list}, "gpt-5-codex")
	if got, _ := out["input"].([]any); len(got) != 1 {
		t.Errorf("list input rewritten: %v", out["input"])
	}
}

func TestShapeBodyKeepsClientInstructions(t *testing.T) {
	out := ShapeBody(map[string]any{"instructions": "be terse"}, "gpt-5-codex")
	if out["instructions"] != "be terse" {
		t.Errorf("client instructions overwritten: %v", out["instructions"])
	}
	// 空白串视为空缺,照样注入。
	out = ShapeBody(map[string]any{"instructions": "  "}, "gpt-5-codex")
	if out["instructions"] == "  " {
		t.Error("blank instructions should be replaced by official prompt")
	}
}

// Qoder 等 BYOK 客户端把系统提示放 input(role=system),订阅端点恒 400
// "System messages are not allowed":文本须镜像进 instructions,条目改写
// 为 developer。
func TestShapeBodyHoistsSystemMessages(t *testing.T) {
	// 字符串 content:改写 developer + 进 instructions(官方 prompt 不再注入)。
	out := ShapeBody(map[string]any{
		"input": []any{
			map[string]any{"type": "message", "role": "system", "content": "你是助手"},
			map[string]any{"type": "message", "role": "user", "content": "hi"},
		},
	}, "gpt-5-codex")
	items, _ := out["input"].([]any)
	sys, _ := items[0].(map[string]any)
	if sys["role"] != "developer" {
		t.Errorf("system item role = %v, want developer", sys["role"])
	}
	if out["instructions"] != "你是助手" {
		t.Errorf("instructions = %v, want hoisted system text", out["instructions"])
	}
	user, _ := items[1].(map[string]any)
	if user["role"] != "user" {
		t.Errorf("user item rewritten: %v", user)
	}

	// 分段 content + 已有 instructions:文本拼接后前置,已有内容垫底。
	out = ShapeBody(map[string]any{
		"instructions": "be terse",
		"input": []any{
			map[string]any{"type": "message", "role": "system", "content": []any{
				map[string]any{"type": "input_text", "text": "甲"},
				map[string]any{"type": "input_text", "text": "乙"},
			}},
		},
	}, "gpt-5-codex")
	if out["instructions"] != "甲乙\n\nbe terse" {
		t.Errorf("instructions = %v, want hoisted text prepended", out["instructions"])
	}

	// 无 system 消息:instructions 仍为官方注入,条目不动。
	out = ShapeBody(map[string]any{
		"input": []any{map[string]any{"type": "message", "role": "user", "content": "hi"}},
	}, "gpt-5-codex")
	items, _ = out["input"].([]any)
	msg, _ := items[0].(map[string]any)
	if msg["role"] != "user" {
		t.Errorf("non-system item rewritten: %v", msg)
	}
	if out["instructions"] == "" || out["instructions"] == "hi" {
		t.Errorf("official instructions missing: %v", out["instructions"])
	}
}

func TestShapeBodyReasoningInclude(t *testing.T) {
	out := ShapeBody(map[string]any{"reasoning": map[string]any{"effort": "high"}}, "gpt-5-codex")
	inc, _ := out["include"].([]any)
	if len(inc) != 1 || inc[0] != "reasoning.encrypted_content" {
		t.Errorf("include = %v", out["include"])
	}
	// 已有同值不重复追加。
	out = ShapeBody(map[string]any{
		"reasoning": map[string]any{"effort": "high"},
		"include":   []any{"reasoning.encrypted_content"},
	}, "gpt-5-codex")
	if inc, _ = out["include"].([]any); len(inc) != 1 {
		t.Errorf("include duplicated: %v", out["include"])
	}
	// 无 reasoning 不加 include。
	out = ShapeBody(map[string]any{}, "gpt-5-codex")
	if _, ok := out["include"]; ok {
		t.Error("include should not be set without reasoning")
	}
}

func TestInstructionsForModel(t *testing.T) {
	cases := map[string]string{
		"gpt-5-codex":        gpt5Codex,
		"gpt-5.1-codex-max":  gpt5Codex,
		"gpt-5.2":            gpt52,
		"gpt-5.1":            gpt51,
		"unknown-future-x":   gpt5Codex,
		"GPT-5-CODEX-IGNcase": gpt5Codex,
	}
	for model, want := range cases {
		if got := InstructionsForModel(model); got != want {
			t.Errorf("InstructionsForModel(%q) picked wrong prompt", model)
		}
	}
	if strings.TrimSpace(gpt5Codex) == "" || strings.TrimSpace(gpt51) == "" || strings.TrimSpace(gpt52) == "" {
		t.Error("embedded prompts must be non-empty")
	}
}

func TestMapSuffix(t *testing.T) {
	if got := MapSuffix("/v1/responses"); got != "/responses" {
		t.Errorf("MapSuffix = %q", got)
	}
	if got := MapSuffix("/v1/other"); got != "/v1/other" {
		t.Errorf("unrelated suffix changed: %q", got)
	}
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func TestSessionID(t *testing.T) {
	a := SessionID("gpt-1", "cache-key-1")
	if !uuidRe.MatchString(a) {
		t.Errorf("not uuid-shaped: %q", a)
	}
	if SessionID("gpt-1", "cache-key-1") != a {
		t.Error("same account+key should be stable")
	}
	if SessionID("gpt-2", "cache-key-1") == a {
		t.Error("different account should isolate")
	}
	if SessionID("gpt-1", "cache-key-2") == a {
		t.Error("different cache key should isolate")
	}
}

func TestHeaders(t *testing.T) {
	h := Headers("at-123", "acc-456", "")
	want := map[string]string{
		"Authorization":      "Bearer at-123",
		"chatgpt-account-id": "acc-456",
		"OpenAI-Beta":        "responses=experimental",
		"Accept":             "text/event-stream",
	}
	for k, v := range want {
		if h[k] != v {
			t.Errorf("header %q = %q, want %q", k, h[k], v)
		}
	}
	if h["originator"] == "" || h["version"] == "" {
		t.Error("originator/version must be set: upstream routes model cohorts by the pair")
	}
	if !strings.Contains(h["User-Agent"], h["originator"]) {
		t.Errorf("UA %q should carry originator", h["User-Agent"])
	}
	for _, k := range []string{"sec-fetch-site", "sec-fetch-mode", "sec-fetch-dest", "priority"} {
		if h[k] == "" {
			t.Errorf("header %q must be set: bare Go requests get a Cloudflare 403 challenge", k)
		}
	}
}

func TestHeadersClientVersion(t *testing.T) {
	if h := Headers("at", "acc", "0.180.0"); h["version"] != "0.180.0" || h["User-Agent"] != "codex_cli_rs/0.180.0" {
		t.Errorf("account version not applied: %v / %v", h["version"], h["User-Agent"])
	}
	if h := Headers("at", "acc", ""); h["version"] != "0.160.0" {
		t.Errorf("blank version must fall back to default, got %q", h["version"])
	}
}
