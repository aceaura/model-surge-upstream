// Package resolve 把 provider/account/model 三层压平成一个请求目标。
// 只回答「目标长什么样」：不接收、不改写、不转发调用方的上游请求体。
package resolve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-upstream/backend/account"
	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/codex"
	"github.com/aceaura/model-surge-upstream/backend/credential"
	"github.com/aceaura/model-surge-upstream/backend/effort"
	"github.com/aceaura/model-surge-upstream/backend/kiro"
	"github.com/aceaura/model-surge-upstream/backend/model"
	"github.com/aceaura/model-surge-upstream/backend/oauth"
	"github.com/aceaura/model-surge-upstream/backend/provider"
)

// ResolvedTarget 是进程内转发与对话服务共用的目标描述。Headers 含认证头，
// 因此 String() 脱敏而 MarshalJSON 输出原值——内部序列化带凭据、日志不带凭据
// 由类型本身保证，不依赖调用点自觉。
//
// Defaults 与 Overrides 不在此合并：缺失才填与强制压盖语义不同，
// 由转发或对话服务在构造上游请求体时分别施加。
type ResolvedTarget struct {
	ProxyID     string            `json:"proxy_id,omitempty"`
	ModelID     string            `json:"model_id"`
	Account     string            `json:"account"`
	ProviderID  string            `json:"provider_id"`
	Protocol    string            `json:"protocol"`
	BaseURL     string            `json:"base_url"`
	NativeModel string            `json:"native_model"`
	Headers     map[string]string `json:"headers"`
	Defaults    json.RawMessage   `json:"defaults"`
	Overrides   json.RawMessage   `json:"overrides"`
	// Efforts 是模型的有效推理档列表（自动模式=上游声明，显式数组=管理员
	// 声明），对话页发送侧按它校验所选档位；空列表表示该模型不支持 effort。
	Efforts []effort.Entry `json:"efforts,omitempty"`
	// EffortFormat 是模型的 effort 写入格式(effort.FormatXxx 枚举):
	// 空=协议内置映射,非空=显式格式压过协议外形(厂商差异的承接点)。
	EffortFormat string `json:"effort_format,omitempty"`
	// EffortIn 是入口 effort 格式(空=auto=现状):非空时转发面按它从上行体
	// 读规范档并剥离残留键,承接 harness/非官方 upstream 的形态差异。
	EffortIn string `json:"effort_in,omitempty"`
	// EffortOff 是 0 档在 anthropic 族上游的关思考落定(空=disabled)。
	EffortOff string `json:"effort_off,omitempty"`
	// EffortBudgets 是档位值→预算 token 覆盖(空=全内置映射),预算类格式生效。
	EffortBudgets map[string]int `json:"effort_budgets,omitempty"`
	// EffortEnabled 是推理档转换总开关:false=转发面不读不写不剥离
	// (reasoning_level 仍消费即删,网关扩展字段不泄漏上游)。
	EffortEnabled bool `json:"effort_enabled"`
	// Strip 是清除配置:点路径列表,上行请求体定稿后按路径整键删除
	// (优先级最高),空列表=不清除。
	Strip []string `json:"strip,omitempty"`
	// RetryMaxAttempts 是瞬时故障最大尝试次数（含首次）；0 仅用于手工构造
	// 目标，读取时按模型默认值 3 处理。kiro 原生链有自己的重试，不叠加。
	RetryMaxAttempts int `json:"retry_max_attempts"`
}

// RetryAttempts 返回转发面实际使用的最大尝试次数（含首次）。
func (t ResolvedTarget) RetryAttempts() int {
	if t.ProviderID == kiro.ProviderID {
		return 1
	}
	if t.RetryMaxAttempts == 0 {
		return model.DefaultRetryMaxAttempts
	}
	return t.RetryMaxAttempts
}

// 认证头名。
const (
	headerAuthorization    = "Authorization"
	headerAnthropicAPIKey  = "x-api-key"
	headerAnthropicVersion = "anthropic-version"
)

// sensitiveHeaders 是日志脱敏时需要遮蔽的头。
var sensitiveHeaders = map[string]bool{
	headerAuthorization:   true,
	headerAnthropicAPIKey: true,
}

func (t ResolvedTarget) String() string {
	return fmt.Sprintf("ResolvedTarget{ModelID:%q Protocol:%q BaseURL:%q NativeModel:%q Headers:%v}",
		t.ModelID, t.Protocol, t.BaseURL, t.NativeModel, redactHeaders(t.Headers))
}

func redactHeaders(h map[string]string) map[string]string {
	out := make(map[string]string, len(h))
	for k, v := range h {
		if sensitiveHeaders[k] {
			out[k] = credential.Mask(v)
			continue
		}
		out[k] = v
	}
	return out
}

// Accounts 与 Models 是 resolve 需要的最小读取能力。
type Accounts interface {
	Get(ctx context.Context, name string) (account.Account, error)
}

type Models interface {
	Get(ctx context.Context, id string) (model.Model, error)
	List(ctx context.Context, account string) ([]model.Model, error)
}

// Tokens 是 OAuth 登录态的 access_token 来源(oauth.Manager 实现):
// 凭据里 token 临期时由它负责续期并落库。
type Tokens interface {
	AccessToken(ctx context.Context, acc account.Account) (string, error)
}

// EffortDeclarations 是上游推理档声明的来源(upmodels.Lister 实现):
// 自动模式的模型按它取 supported_reasoning_levels。nil 表示不装配,
// 自动模式一律视为无声明(不支持)。
type EffortDeclarations interface {
	DeclaredEfforts(ctx context.Context, accountName, nativeModel string) []string
}

type Resolver struct {
	accounts Accounts
	models   Models
	tokens   Tokens
	efforts  EffortDeclarations
}

func NewResolver(accounts Accounts, models Models) *Resolver {
	return &Resolver{accounts: accounts, models: models}
}

// WithTokens 挂上 OAuth token 来源:有 oauth_refresh 形态凭据的账号时
// 必须装配,否则解析到这类账号报错。
func (r *Resolver) WithTokens(t Tokens) *Resolver {
	r.tokens = t
	return r
}

// WithEffortDeclarations 挂上上游推理档声明来源:自动模式模型的有效档位
// 跟随上游 /models 声明,无声明即不支持。
func (r *Resolver) WithEffortDeclarations(d EffortDeclarations) *Resolver {
	r.efforts = d
	return r
}

func (r *Resolver) Resolve(ctx context.Context, modelID string) (ResolvedTarget, error) {
	m, err := r.models.Get(ctx, modelID)
	if err != nil {
		return ResolvedTarget{}, err
	}
	if !m.Enabled {
		return ResolvedTarget{}, apperr.New(apperr.ModelDisabled, fmt.Sprintf("model %q is disabled", modelID))
	}
	acc, err := r.accounts.Get(ctx, m.Account)
	if err != nil {
		return ResolvedTarget{}, err
	}
	if !acc.Enabled {
		return ResolvedTarget{}, apperr.New(apperr.AccountDisabled,
			fmt.Sprintf("account %q is disabled", acc.Name))
	}
	spec, ok := acc.Spec()
	if !ok {
		return ResolvedTarget{}, apperr.New(apperr.InvalidProvider,
			fmt.Sprintf("account %q references unknown provider %q", acc.Name, acc.ProviderID))
	}

	headers, err := r.authHeaders(ctx, spec, acc)
	if err != nil {
		return ResolvedTarget{}, err
	}
	if spec.ID == kiro.ProviderID {
		acc, err = r.accounts.Get(ctx, acc.Name)
		if err != nil {
			return ResolvedTarget{}, err
		}
	}

	return ResolvedTarget{
		ProxyID:          acc.ProxyID,
		ModelID:          m.ID,
		Account:          acc.Name,
		ProviderID:       spec.ID,
		Protocol:         m.Protocol,
		BaseURL:          acc.EffectiveBaseURL(spec),
		NativeModel:      m.NativeModel,
		Headers:          headers,
		Defaults:         m.Defaults,
		Overrides:        m.Overrides,
		Efforts:          r.effectiveEfforts(ctx, acc.Name, m),
		EffortFormat:     effort.NormalizeFormat(m.EffortFormat),
		EffortIn:         m.EffortIn,
		EffortOff:        m.EffortOff,
		EffortBudgets:    m.EffortBudgets,
		EffortEnabled:    m.EffortEnabled,
		Strip:            m.Strip,
		RetryMaxAttempts: m.RetryMaxAttempts,
	}, nil
}

// effectiveEfforts 现算模型的有效档位:显式数组本地归一(写路径已校验,
// 算错只可能是存量脏数据,退回空列表比挡住解析安全);自动模式跟随上游
// 声明,声明来源未装配或查询失败都按无声明(不支持)处置。
func (r *Resolver) effectiveEfforts(ctx context.Context, accountName string, m model.Model) []effort.Entry {
	var declared []string
	if effort.Auto(m.Efforts) && r.efforts != nil {
		declared = r.efforts.DeclaredEfforts(ctx, accountName, m.NativeModel)
	}
	eff, err := effort.Effective(m.Efforts, declared, m.EffortIn)
	if err != nil {
		return []effort.Entry{}
	}
	return eff
}

// HeadersFor 把 authHeaders 暴露给管理面连通性检测等旁路调用:它们刻意
// 不走 Resolve(启用态校验会挡住未启用模型),但 oauth 账号的头构造
// (取活体 token、套 codex 头集)离不开 token 来源。
func (r *Resolver) HeadersFor(ctx context.Context, spec provider.Spec, acc account.Account) (map[string]string, error) {
	return r.authHeaders(ctx, spec, acc)
}

// authHeaders 按凭据形态分派:oauth_refresh 走 token 来源取活体
// access_token 并套 codex 头集(订阅登录态目前只有 codex 一种);
// 其余沿用 provider 声明的静态认证头形态。
func (r *Resolver) authHeaders(ctx context.Context, spec provider.Spec, acc account.Account) (map[string]string, error) {
	if acc.Credential.Kind != provider.CredOAuthRefresh && acc.Credential.Kind != provider.CredKiroRefresh {
		return AuthHeaders(spec, acc), nil
	}
	if r.tokens == nil {
		return nil, apperr.New(apperr.InvalidCredential,
			fmt.Sprintf("account %q uses oauth credential but token source is not wired", acc.Name))
	}
	token, err := r.tokens.AccessToken(ctx, acc)
	if err != nil {
		if errors.Is(err, oauth.ErrNeedsReauth) {
			return nil, apperr.New(apperr.InvalidCredential,
				fmt.Sprintf("account %q login state expired, re-paste credentials", acc.Name))
		}
		return nil, apperr.Wrap(apperr.UpstreamUnavailable, "refresh oauth token", err)
	}
	var out map[string]string
	if spec.ID == kiro.ProviderID {
		acc, err = r.accounts.Get(ctx, acc.Name)
		if err != nil {
			return nil, err
		}
		out = kiro.HeadersFor(token, acc.Credential.ProfileARN, acc.Name)
	} else {
		out = codex.Headers(token, acc.Credential.AccountID, acc.Credential.ClientVersion)
	}
	// 账号自定义头后写,允许运维者覆盖默认头(与静态形态同语义)。
	for k, v := range acc.Headers {
		if strings.EqualFold(k, kiro.HeaderProvider) || strings.EqualFold(k, kiro.HeaderProfileARN) {
			continue
		}
		out[k] = v
	}
	if spec.ID == kiro.ProviderID {
		out[kiro.HeaderProvider] = kiro.ProviderID
		out[kiro.HeaderProfileARN] = acc.Credential.ProfileARN
	} else {
		delete(out, kiro.HeaderProvider)
		delete(out, kiro.HeaderProfileARN)
	}
	return out, nil
}

// AuthHeaders 依 provider 声明的认证头形态生成头，再叠加账号自定义头。
// 账号自定义头后写，允许运维者覆盖默认头（如自建网关的版本要求）。
func AuthHeaders(spec provider.Spec, acc account.Account) map[string]string {
	out := map[string]string{}
	switch spec.Auth {
	case provider.AuthAnthropicKey:
		out[headerAnthropicAPIKey] = acc.Credential.APIKey
		out[headerAnthropicVersion] = provider.AnthropicVersion()
	default:
		out[headerAuthorization] = "Bearer " + acc.Credential.APIKey
	}
	for k, v := range acc.Headers {
		if strings.EqualFold(k, kiro.HeaderProvider) || strings.EqualFold(k, kiro.HeaderProfileARN) {
			continue
		}
		out[k] = v
	}
	return out
}

// Listing 是 Resolver 的模型清单形态：不含凭据。
type Listing struct {
	ID          string `json:"id"`
	Account     string `json:"account"`
	ProviderID  string `json:"provider_id"`
	Protocol    string `json:"protocol"`
	NativeModel string `json:"native_model"`
	Enabled     bool   `json:"enabled"`
	// Efforts 是模型的有效推理档列表(与 Resolve 同口径现算),下游客户端
	// 按它渲染/校验档位;空列表表示该模型不支持 effort。
	Efforts []effort.Entry `json:"efforts"`
}

// List 列举模型并附上其账号的 provider。账号停用时模型一并标记为不可用。
func (r *Resolver) List(ctx context.Context) ([]Listing, error) {
	models, err := r.models.List(ctx, "")
	if err != nil {
		return nil, err
	}
	specByAccount := map[string]string{}
	enabledByAccount := map[string]bool{}
	out := make([]Listing, 0, len(models))
	for _, m := range models {
		providerID, seen := specByAccount[m.Account]
		if !seen {
			acc, err := r.accounts.Get(ctx, m.Account)
			if err != nil {
				return nil, err
			}
			providerID = acc.ProviderID
			specByAccount[m.Account] = providerID
			enabledByAccount[m.Account] = acc.Enabled
		}
		out = append(out, Listing{
			ID:          m.ID,
			Account:     m.Account,
			ProviderID:  providerID,
			Protocol:    m.Protocol,
			NativeModel: m.NativeModel,
			Enabled:     m.Enabled && enabledByAccount[m.Account],
			Efforts:     r.effectiveEfforts(ctx, m.Account, m),
		})
	}
	return out, nil
}
