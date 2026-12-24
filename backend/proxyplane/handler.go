package proxyplane

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/codex"
	"github.com/aceaura/model-surge-upstream/backend/effort"
	"github.com/aceaura/model-surge-upstream/backend/kiro"
	"github.com/aceaura/model-surge-upstream/backend/provider"
	"github.com/aceaura/model-surge-upstream/backend/resolve"
	"github.com/aceaura/model-surge-upstream/backend/ringlog"
	"github.com/aceaura/model-surge-upstream/backend/strip"
	"github.com/aceaura/model-surge-upstream/backend/usage"
)

// bodyLimit 是转发请求的体上限。多模态截图类 agent 会话的 PNG base64 会在
// token 水位远未触发客户端自动压缩前就把 HTTP 体撑到几十 MiB，放宽到 128 MiB；
// 超限必须显式拒绝（413），绝不静默截断成半截 JSON 伪装成语法错误。
const bodyLimit = 128 << 20

const (
	maxRemoteImageBytes = 4 << 20
	remoteImageTimeout  = 15 * time.Second
)

var (
	streamKeepaliveInitialDelay = 30 * time.Second
	streamKeepaliveInterval     = 15 * time.Second
)

// family 是路径形状决定的协议族。不做协议转化：族只用来校验模型的
// 出站协议与客户端期望一致，以及决定错误响应与模型列举的原生形态。
type family string

const (
	familyAnthropic family = "anthropic"
	familyOpenAI    family = "openai"
	familyGemini    family = "gemini"
)

type Handler struct {
	key         []byte
	resolver    Resolver
	client      *http.Client
	egress      Egress
	imageClient *http.Client
	sink        UsageSink
	// invalidator 作废 OAuth 账号当前 access_token;nil 表示未装配
	// OAuth(遇 oauth 账号 401 时只能透传,不能刷新重试)。
	invalidator Invalidator
}

type Egress interface {
	RoundTripper(proxyID string) (http.RoundTripper, error)
}

// Invalidator 上游 401 时作废 OAuth 账号的 access_token(oauth.Manager
// 实现),下次解析强制续期。
type Invalidator interface {
	Invalidate(name, accessToken string)
}

// UsageRecord 转发面旁路统计产出的一次请求记录：不管成功失败都记，
// 失败请求用量为 0，但请求数与状态码要进统计（运维要看失败率）。
type UsageRecord struct {
	Protocol    string
	ModelID     string
	Account     string
	NativeModel string
	Usage       usage.Usage
	StatusCode  int
	IsStreaming bool
	LatencyMS   int64
	DurationMS  int64
	At          time.Time
}

// UsageSink 接收用量记录。在响应透传完成的路径上被调用，
// 实现方必须自己起 goroutine：不能拖慢客户端连接。nil 表示不统计。
type UsageSink func(ctx context.Context, rec UsageRecord)

func NewHandler(apiKey string, resolver Resolver, sink UsageSink) *Handler {
	// 不设整体超时：流式响应可能持续数分钟，生命周期由客户端断开控制。
	tr := http.DefaultTransport.(*http.Transport).Clone()
	return &Handler{
		key:         []byte(apiKey),
		resolver:    resolver,
		client:      &http.Client{Transport: kiro.NewTransport(tr)},
		imageClient: newRemoteImageClient(),
		sink:        sink,
	}
}

// WithInvalidator 挂上 OAuth token 作废器（nil 表示关闭，默认）:
// codex 等 OAuth 账号上游 401 时作废旧 token、重解析、原样重放一次。
func (h *Handler) WithEgress(v Egress) *Handler {
	h.egress = v
	return h
}

func (h *Handler) clientFor(target resolve.ResolvedTarget) (*http.Client, error) {
	if h.egress == nil {
		return h.client, nil
	}
	rt, err := h.egress.RoundTripper(target.ProxyID)
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: rt}, nil
}

func (h *Handler) WithInvalidator(v Invalidator) *Handler {
	h.invalidator = v
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fam, ok := familyOf(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !h.authorized(r) {
		writeFamilyError(w, fam, apperr.New(apperr.Unauthorized, "missing or invalid proxy api key"))
		return
	}

	// 模型列举：客户端启动时发现「我命名的模型」，按族给原生形态。
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case "/v1/models":
			// anthropic 与 openai 客户端都打 /v1/models:按放钥位置
			// 分族——x-api-key 是 Anthropic SDK 的原生位置,其余
			// (Bearer/?key=)按 openai 形态回。
			if r.Header.Get("x-api-key") != "" {
				h.listModels(w, r, familyAnthropic, provider.ProtocolAnthropic)
			} else {
				h.listModels(w, r, familyOpenAI, provider.ProtocolChatCompletions, provider.ProtocolResponses)
			}
		case "/v1beta/models":
			h.listModels(w, r, familyGemini, provider.ProtocolGemini)
		default:
			http.NotFound(w, r)
		}
		return
	}
	if r.Method != http.MethodPost {
		writeFamilyError(w, fam, apperr.New(apperr.InvalidRequest, "method not allowed"))
		return
	}

	if fam == familyGemini {
		h.forwardGemini(w, r, r.URL.Path)
		return
	}
	var want string
	switch {
	case r.URL.Path == "/v1/messages" || strings.HasPrefix(r.URL.Path, "/v1/messages/"):
		// messages 整棵子树(含 count_tokens)都归 anthropic。
		want = provider.ProtocolAnthropic
	case r.URL.Path == "/v1/chat/completions":
		want = provider.ProtocolChatCompletions
	case r.URL.Path == "/v1/responses":
		want = provider.ProtocolResponses
	default:
		http.NotFound(w, r)
		return
	}
	h.forwardWithBodyModel(w, r, fam, r.URL.Path, want)
}

// familyOf 按路径形状定协议族:三族端点天然不撞车(anthropic 的
// /v1/messages、openai 的 /v1/chat/completions 与 /v1/responses、
// gemini 的 /v1beta/...),三协议由此共用一个 base URL,客户端按各自
// 原生路径直配,不再要 /anthropic /openai /gemini 前缀。唯一共用的
// GET /v1/models 在列举分支里按认证头位置二次分族。
func familyOf(path string) (family, bool) {
	switch {
	case path == "/v1/messages" || strings.HasPrefix(path, "/v1/messages/"):
		return familyAnthropic, true
	case path == "/v1/chat/completions", path == "/v1/responses", path == "/v1/models":
		return familyOpenAI, true
	case strings.HasPrefix(path, "/v1beta/"):
		return familyGemini, true
	}
	return "", false
}

// authorized 接受各协议客户端放密钥的原生位置：Bearer（OpenAI）、
// x-api-key（Anthropic）、x-goog-api-key 或 ?key=（Gemini）。
func (h *Handler) authorized(r *http.Request) bool {
	if fam, _ := familyOf(r.URL.Path); fam == familyAnthropic {
		key := r.Header.Get("x-api-key")
		if key != "" && subtle.ConstantTimeCompare([]byte(key), h.key) == 1 {
			return true
		}
	}
	presented := bearerToken(r)
	if presented == "" {
		presented = r.Header.Get("x-api-key")
	}
	if presented == "" {
		presented = r.Header.Get("x-goog-api-key")
	}
	if presented == "" {
		presented = r.URL.Query().Get("key")
	}
	return presented != "" && subtle.ConstantTimeCompare([]byte(presented), h.key) == 1
}

func bearerToken(r *http.Request) string {
	raw := r.Header.Get("Authorization")
	if len(raw) < 7 || !strings.EqualFold(raw[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(raw[7:])
}

func newRemoteImageClient() *http.Client {
	// 远程图片保留公网 IP/重定向 SSRF 防护，不经过账号出口。
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	// Resolve and dial explicitly so redirects and DNS answers cannot reach private services.
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		var lastErr error
		for _, candidate := range ips {
			if !publicRemoteImageIP(candidate.IP) {
				continue
			}
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, errors.New("image host has no public address")
	}
	return &http.Client{Transport: tr, Timeout: remoteImageTimeout}
}

func publicRemoteImageIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() &&
		!ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsMulticast() && !ip.IsUnspecified()
}

func (h *Handler) inlineKimiRemoteImages(ctx context.Context, body map[string]any) error {
	messages, _ := body["messages"].([]any)
	for _, rawMessage := range messages {
		message, _ := rawMessage.(map[string]any)
		content, _ := message["content"].([]any)
		for _, rawBlock := range content {
			block, _ := rawBlock.(map[string]any)
			if block["type"] != "image_url" {
				continue
			}
			image, _ := block["image_url"].(map[string]any)
			rawURL, _ := image["url"].(string)
			if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
				continue
			}
			raw, media, err := h.downloadRemoteImage(ctx, rawURL)
			if err != nil {
				return apperr.Wrap(apperr.InvalidRequest, "invalid remote image", err)
			}
			image["url"] = "data:" + media + ";base64," + base64.StdEncoding.EncodeToString(raw)
		}
	}
	return nil
}

func (h *Handler) downloadRemoteImage(ctx context.Context, rawURL string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", errors.New("invalid image URL")
	}
	resp, err := h.imageClient.Do(req)
	if err != nil {
		return nil, "", errors.New("image download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("image download returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteImageBytes+1))
	if err != nil {
		return nil, "", errors.New("read image failed")
	}
	if len(raw) > maxRemoteImageBytes {
		return nil, "", fmt.Errorf("image exceeds %d bytes", maxRemoteImageBytes)
	}
	media := http.DetectContentType(raw)
	switch media {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return raw, media, nil
	default:
		return nil, "", fmt.Errorf("unsupported image media type %q", media)
	}
}

// readBodyLimited 按 bodyLimit 完整读取请求体。不能用裸 io.LimitReader：
// 它读满上限后主动返回 EOF，使 io.ReadAll 以 err==nil 返回前半截残片，
// 把「体超限」伪装成后续 json.Unmarshal 的 invalid_json 且不留下任何日志。
// http.MaxBytesReader 在超限时返回 *http.MaxBytesError，并通知 http server
// 本次响应后关闭连接（避免客户端继续写入未读字节触发 TCP RST 吞掉 413 响应）。
func readBodyLimited(w http.ResponseWriter, r *http.Request, fam family) ([]byte, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyLimit))
	if err == nil {
		return raw, true
	}
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		ringlog.Push(ringlog.LevelWarn, "proxy", fmt.Sprintf(
			"← reject %s %s: request body exceeds %d MiB limit (content_length=%d)",
			r.Method, r.URL.Path, bodyLimit>>20, r.ContentLength))
		writeFamilyError(w, fam, apperr.New(apperr.RequestTooLarge,
			fmt.Sprintf("request body exceeds the %d MiB limit", bodyLimit>>20)))
		return nil, false
	}
	ringlog.Push(ringlog.LevelWarn, "proxy", fmt.Sprintf(
		"← reject %s %s: read request body failed (content_length=%d, err=%v)",
		r.Method, r.URL.Path, r.ContentLength, err))
	writeFamilyError(w, fam, apperr.New(apperr.InvalidRequest, "read request body failed"))
	return nil, false
}

// rejectInvalidJSON 在完整读取的请求体语法不合法时记 warn 日志并返回 400。
// 日志带底层解析错误与字节数供服务端定位；回给客户端的 message 仍为通用文案。
func rejectInvalidJSON(w http.ResponseWriter, r *http.Request, fam family, rawLen int, err error) {
	ringlog.Push(ringlog.LevelWarn, "proxy", fmt.Sprintf(
		"← reject %s %s: invalid JSON body (bytes=%d, err=%v)",
		r.Method, r.URL.Path, rawLen, err))
	writeFamilyError(w, fam, apperr.New(apperr.InvalidJSON, "request body is not valid json"))
}

// forwardWithBodyModel 处理 anthropic/openai 两族：模型别名在请求体的
// model 字段里。解析 → 校验协议 → 改写 model → 合并参数 → 透传。
func (h *Handler) forwardWithBodyModel(w http.ResponseWriter, r *http.Request, fam family, suffix, wantProtocol string) {
	raw, ok := readBodyLimited(w, r, fam)
	if !ok {
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		rejectInvalidJSON(w, r, fam, len(raw), err)
		return
	}
	var alias string
	_ = json.Unmarshal(fields["model"], &alias)
	if alias == "" {
		writeFamilyError(w, fam, apperr.New(apperr.InvalidRequest, "model is required"))
		return
	}

	target, err := h.resolver.Resolve(r.Context(), alias)
	if err != nil {
		writeFamilyError(w, fam, err)
		return
	}
	if target.Protocol != wantProtocol {
		writeFamilyError(w, fam, apperr.New(apperr.InvalidProtocol,
			fmt.Sprintf("model %q speaks protocol %q, not %q; this gateway does not convert protocols",
				alias, target.Protocol, wantProtocol)))
		return
	}

	keepNumbers := target.ProviderID == kiro.ProviderID
	var obj map[string]any
	if keepNumbers {
		// Preserve surrogate code points and integer versus float identity for Kiro.
		obj, err = kiro.DecodeJSON(raw)
	} else {
		err = json.NewDecoder(bytes.NewReader(raw)).Decode(&obj)
	}
	if err != nil {
		rejectInvalidJSON(w, r, fam, len(raw), err)
		return
	}
	obj["model"] = target.NativeModel
	// reasoning_level 是网关自有的顶层数字档:命中模型声明的档位即消费
	// (不进上游)并给思考开关/档位参数赋值。映射在 defaults 合并后施加——
	// 映射恒压 defaults 与客户端参数;overrides 最后合并仍可压盖(强制值
	// 优先级最高)。
	merged := mergeParams(rawObject(target.Defaults, keepNumbers), obj)
	applyReasoningLevel(target, merged)
	merged = mergeParams(merged, rawObject(target.Overrides, keepNumbers))
	// OpenAI 流式默认不回 usage，统计会全盲。仅当客户端要流式时注入
	// include_usage：非流式响应本就带 usage，不碰请求体。
	if wantProtocol == provider.ProtocolChatCompletions {
		if stream, _ := merged["stream"].(bool); stream {
			opts, _ := merged["stream_options"].(map[string]any)
			if opts == nil {
				opts = map[string]any{}
			}
			if _, ok := opts["include_usage"]; !ok {
				opts["include_usage"] = true
				merged["stream_options"] = opts
			}
		}
	}
	// codex 订阅端点的硬约束(store/stream/剥采样参数/instructions)与
	// 路径映射(/v1/responses→/responses)最后应用:压过 defaults/overrides。
	if target.ProviderID == codex.ProviderID {
		merged = codex.ShapeBody(merged, target.NativeModel)
		suffix = codex.MapSuffix(suffix)
	}
	// 清除配置最后施加:请求体定稿后按点路径整键删除,优先级高于
	// defaults/overrides 与协议整形,是剔除上游不收字段的最终手段。
	strip.Apply(merged, target.Strip)
	if target.ProviderID == "kimi.global.subscribe.coding" && wantProtocol == provider.ProtocolChatCompletions {
		if err := h.inlineKimiRemoteImages(r.Context(), merged); err != nil {
			writeFamilyError(w, fam, err)
			return
		}
	}
	h.forward(w, r, fam, target, suffix, merged)
}

// forwardGemini 处理 gemini 族：模型别名在路径里
// （/v1beta/models/{别名}:generateContent 等），体里没有 model 字段。
// 别名含 / 时无法从路径还原，直接拒绝——这类别名请走另外两族。
func (h *Handler) forwardGemini(w http.ResponseWriter, r *http.Request, suffix string) {
	rest, ok := strings.CutPrefix(suffix, "/v1beta/models/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	alias, tail, _ := strings.Cut(rest, ":")
	if alias == "" || strings.Contains(alias, "/") {
		writeFamilyError(w, familyGemini, apperr.New(apperr.InvalidRequest,
			"gemini model alias must be a single path segment"))
		return
	}

	target, err := h.resolver.Resolve(r.Context(), alias)
	if err != nil {
		writeFamilyError(w, familyGemini, err)
		return
	}
	if target.Protocol != provider.ProtocolGemini {
		writeFamilyError(w, familyGemini, apperr.New(apperr.InvalidProtocol,
			fmt.Sprintf("model %q speaks protocol %q, not %q; this gateway does not convert protocols",
				alias, target.Protocol, provider.ProtocolGemini)))
		return
	}

	raw, ok := readBodyLimited(w, r, familyGemini)
	if !ok {
		return
	}
	var obj map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &obj); err != nil {
			rejectInvalidJSON(w, r, familyGemini, len(raw), err)
			return
		}
	} else {
		obj = map[string]any{}
	}
	merged := mergeParams(rawObject(target.Defaults, false), obj)
	applyReasoningLevel(target, merged)
	merged = mergeParams(merged, rawObject(target.Overrides, false))

	newSuffix := "/v1beta/models/" + target.NativeModel
	if tail != "" {
		newSuffix += ":" + tail
	}
	// 清除配置最后施加:与标准族同口径(见 forwardJSON 尾部)。
	strip.Apply(merged, target.Strip)
	h.forward(w, r, familyGemini, target, newSuffix, merged)
}

// forward 把改写后的请求发往解析出的上游，并把响应（含流式）原样回传。
// 回传的同时旁路嗅探用量：统计失败或无用量都不影响透传本身。
// codex 等 OAuth 账号遇 401 时作废旧 token、重解析、原样重放一次:
// 订阅登录态的 access_token 短命,401 多半是服务端提前作废。
func (h *Handler) forward(w http.ResponseWriter, r *http.Request, fam family, target resolve.ResolvedTarget, suffix string, body map[string]any) {
	var encoded []byte
	var err error
	if target.ProviderID == kiro.ProviderID {
		encoded, err = kiro.EncodeJSON(body)
	} else {
		encoded, err = json.Marshal(body)
	}
	if err != nil {
		writeFamilyError(w, fam, apperr.New(apperr.InvalidJSON, "re-encode request body failed"))
		return
	}
	isStream, _ := body["stream"].(bool)

	url := provider.UpstreamURL(target.ProviderID, target.BaseURL, suffix)
	if q := stripKeyQuery(r.URL.RawQuery); q != "" {
		url += "?" + q
	}
	// 调试日志:最终发给上游的请求体(长文本字段换占位,参数原样)。
	// model= 与 account= 键值成对出现,日志页按键值筛选(账号过滤依赖 account=)。
	ringlog.Push(ringlog.LevelInfo, "proxy", fmt.Sprintf("→ %s %s model=%s account=%s native=%s body=%s",
		r.Method, url, target.ModelID, target.Account, target.NativeModel, marshalDebug(requestDebugView(body))))
	// 请求体字节固定,重试时按新头集重建请求。
	build := func(headers map[string]string) (*http.Request, error) {
		up, err := http.NewRequestWithContext(r.Context(), http.MethodPost, url, bytes.NewReader(encoded))
		if err != nil {
			return nil, err
		}
		copyHeaders(up.Header, r.Header, stripRequestHeaders)
		up.Header.Del(kiro.HeaderProvider)
		up.Header.Del(kiro.HeaderProfileARN)
		up.Header.Set("Content-Type", "application/json")
		if target.ProviderID == codex.ProviderID {
			// 客户端自带的会话头一律作废(sub2api 同款):session 由服务端
			// 按账号+prompt_cache_key 派生,防串号遥测。
			for _, k := range []string{"session_id", "conversation_id", "x-client-request-id"} {
				up.Header.Del(k)
			}
			key, _ := body["prompt_cache_key"].(string)
			sid := codex.SessionID(target.Account, key)
			up.Header.Set("session_id", sid)
			up.Header.Set("conversation_id", sid)
			up.Header.Set("x-client-request-id", randomUUID())
		}
		// 认证头最后写：账号形态（含自定义头叠加）压过客户端带来的任何认证痕迹。
		for k, v := range headers {
			up.Header.Set(k, v)
		}
		key, _ := body["prompt_cache_key"].(string)
		provider.ApplyRequestHeaders(target.ProviderID, target.Protocol, target.Account, "proxy:"+key, up.Header)
		return up, nil
	}

	start := time.Now()
	up, err := build(target.Headers)
	if err != nil {
		writeFamilyError(w, fam, apperr.Wrap(apperr.UpstreamUnavailable, "build upstream request", err))
		return
	}
	var keepalive *streamKeepalive
	if target.ProviderID == kiro.ProviderID && isStream {
		keepalive = newStreamKeepalive(w)
		w = keepalive
		keepalive.start()
		defer keepalive.stop()
	}
	writeError := func(err error) {
		if keepalive != nil && keepalive.stopAndCommitted() {
			writeStreamFamilyError(w, fam, err)
			return
		}
		writeFamilyError(w, fam, err)
	}
	resp, err := h.doWithRetry(up, build, target)
	if err != nil {
		ringlog.Push(ringlog.LevelWarn, "proxy", fmt.Sprintf("← error model=%s account=%s: %v", target.ModelID, target.Account, err))
		// kiro 传输层的请求校验错误(unsupported path/超长度/max_tokens 缺失等)
		// 归为 400,与 FastAPI 422 一致;其余仍按上游不可用 502。
		if apperr.Is(err, apperr.InvalidRequest) {
			writeError(err)
			h.record(r.Context(), target, isStream, usage.Usage{}, http.StatusBadRequest, 0, time.Since(start))
			return
		}
		if apperr.Is(err, apperr.EgressUnavailable) {
			writeError(err)
			h.record(r.Context(), target, isStream, usage.Usage{}, http.StatusBadGateway, 0, time.Since(start))
			return
		}
		// network_errors.py: 超时类网络错误(含首 token 耗尽)回 504。
		if errors.Is(err, kiro.ErrUpstreamTimeout) {
			writeError(apperr.Wrap(apperr.UpstreamTimeout, "upstream request timed out", err))
			h.record(r.Context(), target, isStream, usage.Usage{}, http.StatusGatewayTimeout, 0, time.Since(start))
			return
		}
		writeError(apperr.Wrap(apperr.UpstreamUnavailable, "upstream request failed", err))
		h.record(r.Context(), target, isStream, usage.Usage{}, http.StatusBadGateway, 0, time.Since(start))
		return
	}

	// OAuth 账号 401:作废旧 token 重解析重放一次;仍 401 则原样透传给客户端。
	// Kiro 额外把 403 当作令牌失效(KiroaaS auth.py 的 reactive refresh 走 403)。
	refreshable := resp.StatusCode == http.StatusUnauthorized &&
		(target.ProviderID == codex.ProviderID || target.ProviderID == kiro.ProviderID)
	refreshable = refreshable || (resp.StatusCode == http.StatusForbidden && target.ProviderID == kiro.ProviderID)
	if refreshable && h.invalidator != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		ringlog.Push(ringlog.LevelWarn, "proxy", fmt.Sprintf("← %d model=%s account=%s: invalidate access token and retry once",
			resp.StatusCode, target.ModelID, target.Account))
		h.invalidator.Invalidate(target.Account, bearerTokenValue(target.Headers))
		fresh, rerr := h.resolver.Resolve(r.Context(), target.ModelID)
		if rerr != nil {
			writeError(rerr)
			h.record(r.Context(), target, isStream, usage.Usage{}, http.StatusUnauthorized, 0, time.Since(start))
			return
		}
		target = fresh
		url = provider.UpstreamURL(target.ProviderID, target.BaseURL, suffix)
		if q := stripKeyQuery(r.URL.RawQuery); q != "" {
			url += "?" + q
		}
		if up, err = build(target.Headers); err == nil {
			resp, err = h.doWithRetry(up, build, target)
		}
		if err != nil {
			ringlog.Push(ringlog.LevelWarn, "proxy", fmt.Sprintf("← error model=%s account=%s: %v", target.ModelID, target.Account, err))
			if apperr.Is(err, apperr.EgressUnavailable) {
				writeError(err)
				h.record(r.Context(), target, isStream, usage.Usage{}, http.StatusBadGateway, 0, time.Since(start))
				return
			}
			if errors.Is(err, kiro.ErrUpstreamTimeout) {
				writeError(apperr.Wrap(apperr.UpstreamTimeout, "upstream retry timed out", err))
				h.record(r.Context(), target, isStream, usage.Usage{}, http.StatusGatewayTimeout, 0, time.Since(start))
				return
			}
			writeError(apperr.Wrap(apperr.UpstreamUnavailable, "upstream retry failed", err))
			h.record(r.Context(), target, isStream, usage.Usage{}, http.StatusBadGateway, 0, time.Since(start))
			return
		}
	}
	defer resp.Body.Close()

	keepaliveCommitted := false
	if keepalive != nil {
		keepalive.stop()
		keepaliveCommitted = keepalive.committed()
	}
	contentType := resp.Header.Get("Content-Type")
	// Codex 强制 SSE，但上游可能标为 text/plain。
	if target.ProviderID == codex.ProviderID {
		contentType = "text/event-stream"
	}
	if keepaliveCommitted {
		contentType = "text/event-stream"
	}
	sniffer := usage.NewSniffer(target.Protocol, contentType)
	out := &usageWriter{ResponseWriter: w, sniffer: sniffer, start: start}

	if !keepaliveCommitted {
		copyHeaders(w.Header(), resp.Header, stripResponseHeaders)
	}
	w.WriteHeader(resp.StatusCode)
	var responseBody io.Reader = resp.Body
	if keepaliveCommitted && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if readErr == nil && json.Valid(data) {
			responseBody = bytes.NewReader(streamErrorEvent(fam, data))
		} else {
			if readErr == nil {
				readErr = errors.New("upstream error response is not valid JSON")
			}
			responseBody = bytes.NewReader(streamFamilyErrorEvent(fam,
				apperr.Wrap(apperr.UpstreamUnavailable, "upstream returned an unreadable error response", readErr)))
		}
	}
	// 每次写入后立即 flush：SSE 逐事件到达客户端，不等缓冲区填满。
	// 旁路捕获响应字节(限长)供调试日志,不影响透传本身。
	capBody := &cappedWriter{}
	n, _ := io.Copy(out, io.TeeReader(responseBody, capBody))

	u, _ := sniffer.Result()
	h.record(r.Context(), target, isStream, u, resp.StatusCode, out.latency, time.Since(start))

	level := ringlog.LevelInfo
	if resp.StatusCode >= 400 {
		level = ringlog.LevelWarn
	}
	ringlog.Push(level, "proxy", fmt.Sprintf("← %d %s model=%s account=%s (%d bytes) body=%s",
		resp.StatusCode, contentType, target.ModelID, target.Account, n, responseDebugText(capBody.buf.Bytes(), n)))
}

// bearerTokenValue 从头集里取出 Bearer 载荷;取不到返回空串。
func bearerTokenValue(headers map[string]string) string {
	auth := headers["Authorization"]
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(auth[7:])
}

// randomUUID 生成 v4 形态 UUID,供 x-client-request-id 使用。
func randomUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(b[0:4]), hex.EncodeToString(b[4:6]),
		hex.EncodeToString(b[6:8]), hex.EncodeToString(b[8:10]),
		hex.EncodeToString(b[10:16]))
}

// record 把一次转发的用量交给 sink。sink 为 nil（统计未装配）即无操作；
// 上下文取 WithoutCancel：handler 返回后请求上下文即取消，落库不能跟着取消。
func (h *Handler) record(ctx context.Context, target resolve.ResolvedTarget, isStream bool, u usage.Usage, status int, latency, duration time.Duration) {
	if h.sink == nil {
		return
	}
	rec := UsageRecord{
		Protocol:    target.Protocol,
		ModelID:     target.ModelID,
		Account:     target.Account,
		NativeModel: target.NativeModel,
		Usage:       u,
		StatusCode:  status,
		IsStreaming: isStream,
		LatencyMS:   latency.Milliseconds(),
		DurationMS:  duration.Milliseconds(),
		At:          time.Now(),
	}
	h.sink(context.WithoutCancel(ctx), rec)
}

// usageWriter 透传响应的同时把字节喂给嗅探器，并记首字节时延。
type usageWriter struct {
	http.ResponseWriter
	sniffer *usage.Sniffer
	start   time.Time
	latency time.Duration
	primed  bool
}

func (u *usageWriter) Write(p []byte) (int, error) {
	if !u.primed {
		u.latency = time.Since(u.start)
		u.primed = true
	}
	u.sniffer.Write(p)
	n, err := u.ResponseWriter.Write(p)
	if f, ok := u.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	return n, err
}

// streamKeepalive 在 Kiro 等原生首块期间先建立下游 SSE。首块前的快速错误仍
// 保留原 HTTP 状态；保活一旦提交，后续错误只能按流内事件交付。
type streamKeepalive struct {
	writer http.ResponseWriter

	mu          sync.Mutex
	headersSent bool
	sent        bool
	done        chan struct{}
	stopOnce    sync.Once
	wg          sync.WaitGroup
}

func newStreamKeepalive(w http.ResponseWriter) *streamKeepalive {
	return &streamKeepalive{writer: w, done: make(chan struct{})}
}

func (s *streamKeepalive) start() {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		timer := time.NewTimer(streamKeepaliveInitialDelay)
		defer timer.Stop()
		for {
			select {
			case <-s.done:
				return
			case <-timer.C:
				s.writeHeartbeat()
				timer.Reset(streamKeepaliveInterval)
			}
		}
	}()
}

func (s *streamKeepalive) stop() {
	s.stopOnce.Do(func() { close(s.done) })
	s.wg.Wait()
}

func (s *streamKeepalive) stopAndCommitted() bool {
	s.stop()
	return s.committed()
}

func (s *streamKeepalive) committed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent
}

func (s *streamKeepalive) writeHeartbeat() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.headersSent && !s.sent {
		return
	}
	if !s.headersSent {
		h := s.writer.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Accel-Buffering", "no")
		s.headersSent = true
		s.sent = true
		s.writer.WriteHeader(http.StatusOK)
	}
	_, _ = io.WriteString(s.writer, ": keep-alive\n\n")
	if f, ok := s.writer.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *streamKeepalive) Header() http.Header { return s.writer.Header() }

func (s *streamKeepalive) WriteHeader(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.headersSent {
		return
	}
	s.headersSent = true
	s.writer.WriteHeader(status)
}

func (s *streamKeepalive) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.headersSent {
		s.headersSent = true
		s.writer.WriteHeader(http.StatusOK)
	}
	n, err := s.writer.Write(p)
	if f, ok := s.writer.(http.Flusher); ok {
		f.Flush()
	}
	return n, err
}

func (s *streamKeepalive) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.writer.(http.Flusher); ok {
		f.Flush()
	}
}

// listModels 按族输出原生形态的命名模型清单。只列启用中且协议匹配的：
// 不做转化，客户端用不了其它协议的模型，列出来只会误导。
func (h *Handler) listModels(w http.ResponseWriter, r *http.Request, fam family, protocols ...string) {
	listing, err := h.resolver.List(r.Context())
	if err != nil {
		writeFamilyError(w, fam, err)
		return
	}
	match := map[string]bool{}
	for _, p := range protocols {
		match[p] = true
	}

	w.Header().Set("Content-Type", "application/json")
	switch fam {
	case familyAnthropic:
		data := []any{}
		for _, m := range listing {
			if !m.Enabled || !match[m.Protocol] {
				continue
			}
			data = append(data, map[string]any{
				"id": m.ID, "type": "model", "display_name": m.ID,
				"created_at": time.Now().UTC().Format(time.RFC3339),
				"efforts":    m.Efforts,
			})
		}
		body := map[string]any{"data": data, "has_more": false}
		if len(data) > 0 {
			body["first_id"] = data[0].(map[string]any)["id"]
			body["last_id"] = data[len(data)-1].(map[string]any)["id"]
		}
		_ = json.NewEncoder(w).Encode(body)
	case familyGemini:
		models := []any{}
		for _, m := range listing {
			if !m.Enabled || !match[m.Protocol] || strings.Contains(m.ID, "/") {
				continue
			}
			models = append(models, map[string]any{
				"name": "models/" + m.ID, "displayName": m.ID,
				"efforts": m.Efforts,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"models": models})
	default: // openai
		data := []any{}
		for _, m := range listing {
			if !m.Enabled || !match[m.Protocol] {
				continue
			}
			data = append(data, map[string]any{
				"id": m.ID, "object": "model", "created": 0, "owned_by": m.ProviderID,
				"efforts": m.Efforts,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	}
}

// applyReasoningLevel 通用档位映射:reasoning_level 是本网关的扩展字段,
// 消费即删(未命中也不得泄漏上游)。入口格式显式声明时先按它从体里读规范档
// (harness 自带 effort 字段的主路径),未命中回退 reasoning_level 数字档;
// 命中后先矫正进声明表(Coerce 就低不就高,越界数字档钳末行,改写落
// ringlog),再剥离入口残留键(声明了入口格式即剥;先剥后写才不会吃掉上游刚写的
// 同名字段),最后按模型的上游格式(effort_format,空=协议内置)格式化进请求体。
func applyReasoningLevel(target resolve.ResolvedTarget, body map[string]any) {
	// 总开关关闭:不读不写不剥离,但 reasoning_level 仍消费即删(扩展字段不泄漏)。
	if !target.EffortEnabled {
		delete(body, "reasoning_level")
		return
	}
	value, hit := "", false
	if target.EffortIn != "" {
		value, hit = effort.Read(target.EffortIn, body, target.Efforts, target.EffortBudgets)
	}
	level, hasLevel := reasoningLevel(body["reasoning_level"])
	delete(body, "reasoning_level")
	if !hit && hasLevel {
		value, hit = effort.LevelOf(target.Efforts, level)
		if !hit && len(target.Efforts) > 0 {
			// 数字档越界(超出声明行数)钳到末行最高档,不再静默吞没;
			// 负数/非数在 reasoningLevel 已视为未提供,不走到这里。
			if n, err := strconv.Atoi(level); err == nil && n >= len(target.Efforts) {
				value = target.Efforts[len(target.Efforts)-1].Value
				hit = true
				ringlog.Push(ringlog.LevelInfo, "proxy", fmt.Sprintf(
					"model effort coerced: reasoning_level %s→%s(越界钳末行) model=%s",
					level, value, target.ModelID))
			}
		}
	}
	if !hit {
		return
	}
	// 矫正进声明表(就低不就高):未声明值不再原样写给上游撞
	// unsupported_value;发生改写即写 ringlog 告知实际用了哪档。
	if coerced, changed := effort.Coerce(value, target.Efforts); changed {
		ringlog.Push(ringlog.LevelInfo, "proxy", fmt.Sprintf(
			"model effort coerced: %s→%s model=%s", value, coerced, target.ModelID))
		value = coerced
	}
	// 先清场再写上游(用户硬性要求):体里全部已知档位键(八格式并集)一律
	// 清除,客户端残留的旧形态字段不与新写入字段并存污染上行;Read 已取到
	// 规范档,清除不再依赖入口键,先清后写也不会吃掉上游刚写的同名字段。
	effort.StripAll(body)
	effort.Write(target.EffortFormat, target.Protocol, body, value,
		target.EffortOff, target.EffortBudgets, effort.BodyMaxTokens(target.Protocol, body))
}

// reasoningLevel 归一 reasoning_level 的取值:字符串("2")与整数
// 字面量(2)都认,空串/负数/小数/其他类型视为未提供。
func reasoningLevel(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		s := strings.TrimSpace(t)
		return s, s != ""
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return reasoningLevel(f)
		}
	case float64:
		if t >= 0 && t == math.Trunc(t) {
			return strconv.FormatInt(int64(t), 10), true
		}
	}
	return "", false
}

// rawObject 把 defaults/overrides 的 RawMessage 读成对象；空或 null 视为 {}。
func rawObject(raw json.RawMessage, keepNumbers bool) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	if keepNumbers {
		var err error
		out, err = kiro.DecodeJSON(raw)
		if err != nil {
			return map[string]any{}
		}
	} else {
		_ = json.Unmarshal(raw, &out)
	}
	if out == nil {
		return map[string]any{}
	}
	return out
}

// mergeParams 递归合并：overlay 压 base，对象深合并，数组与标量整体替换。
// 与 api.md 3.5 约定给调用方的合并语义一致，转发面把它挪到服务端执行。
func mergeParams(base, overlay map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(overlay))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overlay {
		if ov, ok := v.(map[string]any); ok {
			if bv, ok := out[k].(map[string]any); ok {
				out[k] = mergeParams(bv, ov)
				continue
			}
		}
		out[k] = v
	}
	return out
}

// 认证与逐跳头不进上游。Content-Length/Host 由 Go 按新体与目标重建。
var stripRequestHeaders = map[string]bool{
	"authorization":     true,
	"x-api-key":         true,
	"x-goog-api-key":    true,
	"content-length":    true,
	"connection":        true,
	"keep-alive":        true,
	"proxy-connection":  true,
	"te":                true,
	"trailer":           true,
	"transfer-encoding": true,
	"upgrade":           true,
}

var stripResponseHeaders = map[string]bool{
	"connection":        true,
	"keep-alive":        true,
	"te":                true,
	"trailer":           true,
	"transfer-encoding": true,
	"upgrade":           true,
}

func copyHeaders(dst, src http.Header, skip map[string]bool) {
	for k, vs := range src {
		if skip[strings.ToLower(k)] {
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

// stripKeyQuery 摘掉 gemini 风格的 ?key= 凭据参数，其余查询串原样保留。
func stripKeyQuery(raw string) string {
	parts := strings.Split(raw, "&")
	kept := parts[:0]
	for _, p := range parts {
		if strings.HasPrefix(strings.ToLower(p), "key=") {
			continue
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, "&")
}
