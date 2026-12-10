package httpapi

import (
	"context"
	"net/http"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/egress"
)

// EgressManager 是管理面固定代理能力。EgressCatalog 已供账号视图使用，具体
// Service 同时实现此接口；测试与未装配场景仍可只提供目录桩。
type EgressManager interface {
	EgressCatalog
	ListProfileViews(context.Context) ([]egress.ProfileView, error)
	GetProfileView(context.Context, string) (egress.ProfileView, error)
	CreateFixed(context.Context, egress.Profile) (egress.ProfileView, error)
	UpdateFixed(context.Context, string, egress.FixedPatch) (egress.ProfileView, error)
	DeleteProfile(context.Context, string) error
	TestProfile(context.Context, string) (egress.TestResult, error)
	TestDraft(context.Context, egress.Profile, string) (egress.TestResult, error)
}

type egressProxyRequest struct {
	Kind     egress.Kind `json:"kind"`
	Name     string      `json:"name"`
	Scheme   string      `json:"scheme"`
	Host     string      `json:"host"`
	Port     int         `json:"port"`
	Username string      `json:"username"`
	Password *string     `json:"password"`
}

func (r egressProxyRequest) profile() egress.Profile {
	profile := egress.Profile{
		Kind: r.Kind, Name: r.Name, Scheme: r.Scheme, Host: r.Host,
		Port: r.Port, Username: r.Username,
	}
	if r.Password != nil {
		profile.Password = *r.Password
	}
	return profile
}

func (r egressProxyRequest) patch() egress.FixedPatch {
	return egress.FixedPatch{
		Kind: r.Kind, Name: r.Name, Scheme: r.Scheme, Host: r.Host,
		Port: r.Port, Username: r.Username, Password: r.Password,
	}
}

func (h handler) egressManager() (EgressManager, bool) {
	manager, ok := h.EgressCatalog.(EgressManager)
	return manager, ok
}

func requireEgressManager(w http.ResponseWriter, h handler) (EgressManager, bool) {
	manager, ok := h.egressManager()
	if !ok {
		writeCode(w, apperr.StorageError, "egress service is not configured")
	}
	return manager, ok
}

func (h handler) listEgressProfiles(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressManager(w, h)
	if !ok {
		return
	}
	profiles, err := manager.ListProfileViews(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proxies": profiles})
}

func (h handler) getEgressProfile(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressManager(w, h)
	if !ok {
		return
	}
	profile, err := manager.GetProfileView(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proxy": profile})
}

func (h handler) createEgressProfile(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressManager(w, h)
	if !ok {
		return
	}
	var req egressProxyRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Kind != "" && req.Kind != egress.KindFixed {
		writeCode(w, apperr.InvalidRequest, "kind: 代理类型无效")
		return
	}
	profile, err := manager.CreateFixed(r.Context(), req.profile())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"proxy": profile})
}

func (h handler) updateEgressProfile(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressManager(w, h)
	if !ok {
		return
	}
	var req egressProxyRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Kind != "" && req.Kind != egress.KindFixed {
		writeCode(w, apperr.InvalidRequest, "kind: 代理类型不可修改")
		return
	}
	profile, err := manager.UpdateFixed(r.Context(), r.PathValue("id"), req.patch())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proxy": profile})
}

func (h handler) deleteEgressProfile(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressManager(w, h)
	if !ok {
		return
	}
	if err := manager.DeleteProfile(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h handler) testEgressProfile(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressManager(w, h)
	if !ok {
		return
	}
	result, err := manager.TestProfile(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": result})
}

func (h handler) testEgressDraft(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressManager(w, h)
	if !ok {
		return
	}
	var req struct {
		Draft      egressProxyRequest `json:"draft"`
		FallbackID string             `json:"fallback_id"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	result, err := manager.TestDraft(r.Context(), req.Draft.profile(), req.FallbackID)
	if err != nil {
		writeError(w, err)
		return
	}
	// Service 已脱敏；接口层再用本次草稿密码兜底，防止其他实现意外泄露。
	if req.Draft.Password != nil {
		result.Error = egress.RedactText(result.Error, *req.Draft.Password)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": result})
}
