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
	Status() egress.CoreStatus
	ListProfileViews(context.Context) ([]egress.ProfileView, error)
	GetProfileView(context.Context, string) (egress.ProfileView, error)
	CreateFixed(context.Context, egress.Profile) (egress.ProfileView, error)
	UpdateFixed(context.Context, string, egress.FixedPatch) (egress.ProfileView, error)
	DeleteProfile(context.Context, string) error
	TestProfile(context.Context, string) (egress.TestResult, error)
	TestDraft(context.Context, egress.Profile, string) (egress.TestResult, error)
}

type EgressSubscriptionManager interface {
	ListSubscriptions(context.Context) ([]egress.SubscriptionView, error)
	GetSubscription(context.Context, string) (egress.SubscriptionView, error)
	CreateSubscription(context.Context, egress.Subscription) (egress.SubscriptionView, error)
	UpdateSubscription(context.Context, string, egress.SubscriptionPatch) (egress.SubscriptionView, error)
	RefreshSubscription(context.Context, string) (egress.SubscriptionView, error)
	DeleteSubscription(context.Context, string) error
	CreateFromNode(context.Context, egress.Profile) (egress.ProfileView, error)
	UpdateNodeProfile(context.Context, string, egress.NodeProfilePatch) (egress.ProfileView, error)
	Nodes(context.Context, string, string, string) ([]egress.NodeView, error)
	Delay(context.Context, string, []string) (map[string]egress.DelayResult, error)
}

type egressProxyRequest struct {
	Kind           egress.Kind `json:"kind"`
	Name           string      `json:"name"`
	Scheme         string      `json:"scheme"`
	Host           string      `json:"host"`
	Port           int         `json:"port"`
	Username       string      `json:"username"`
	Password       *string     `json:"password"`
	SubscriptionID string      `json:"subscription_id"`
	NodeName       string      `json:"node_name"`
}

func (r egressProxyRequest) profile() egress.Profile {
	profile := egress.Profile{
		Kind: r.Kind, Name: r.Name, Scheme: r.Scheme, Host: r.Host,
		Port: r.Port, Username: r.Username, SubscriptionID: r.SubscriptionID, NodeName: r.NodeName,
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

func (h handler) getEgressStatus(w http.ResponseWriter, _ *http.Request) {
	manager, ok := h.egressManager()
	if !ok {
		writeJSON(w, http.StatusOK, egress.CoreStatus{State: egress.CoreDisabled})
		return
	}
	writeJSON(w, http.StatusOK, manager.Status())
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
	if req.Kind == egress.KindSubscription {
		subscriptions, ok := h.EgressCatalog.(EgressSubscriptionManager)
		if !ok {
			writeCode(w, apperr.EgressUnavailable, "Mihomo 核心未接入")
			return
		}
		profile, err := subscriptions.CreateFromNode(r.Context(), req.profile())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"proxy": profile})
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
	existing, err := manager.GetProfileView(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if req.Kind != "" && req.Kind != existing.Kind {
		writeCode(w, apperr.InvalidRequest, "kind: 代理类型不可修改")
		return
	}
	if existing.Kind == egress.KindSubscription {
		subscriptions, ok := h.EgressCatalog.(EgressSubscriptionManager)
		if !ok {
			writeCode(w, apperr.EgressUnavailable, "Mihomo 核心未接入")
			return
		}
		profile, err := subscriptions.UpdateNodeProfile(r.Context(), r.PathValue("id"), egress.NodeProfilePatch{
			Name: req.Name, SubscriptionID: req.SubscriptionID, NodeName: req.NodeName,
		})
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"proxy": profile})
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

type egressSubscriptionRequest struct {
	Name            string  `json:"name"`
	URL             *string `json:"url"`
	AutoUpdate      bool    `json:"auto_update"`
	IntervalMinutes int     `json:"interval_minutes"`
}

func requireEgressSubscriptions(w http.ResponseWriter, h handler) (EgressSubscriptionManager, bool) {
	manager, ok := h.EgressCatalog.(EgressSubscriptionManager)
	if !ok {
		writeCode(w, apperr.EgressUnavailable, "Mihomo 核心未接入")
	}
	return manager, ok
}

func (h handler) listEgressSubscriptions(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressSubscriptions(w, h)
	if !ok {
		return
	}
	subscriptions, err := manager.ListSubscriptions(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": subscriptions})
}

func (h handler) getEgressSubscription(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressSubscriptions(w, h)
	if !ok {
		return
	}
	subscription, err := manager.GetSubscription(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription": subscription})
}

func (h handler) createEgressSubscription(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressSubscriptions(w, h)
	if !ok {
		return
	}
	var req egressSubscriptionRequest
	if !decodeBody(w, r, &req) {
		return
	}
	subscription := egress.Subscription{Name: req.Name, AutoUpdate: req.AutoUpdate, IntervalMinutes: req.IntervalMinutes}
	if req.URL != nil {
		subscription.URL = *req.URL
	}
	created, err := manager.CreateSubscription(r.Context(), subscription)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"subscription": created})
}

func (h handler) updateEgressSubscription(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressSubscriptions(w, h)
	if !ok {
		return
	}
	var req egressSubscriptionRequest
	if !decodeBody(w, r, &req) {
		return
	}
	updated, err := manager.UpdateSubscription(r.Context(), r.PathValue("id"), egress.SubscriptionPatch{
		Name: req.Name, URL: req.URL, AutoUpdate: req.AutoUpdate, IntervalMinutes: req.IntervalMinutes,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription": updated})
}

func (h handler) deleteEgressSubscription(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressSubscriptions(w, h)
	if !ok {
		return
	}
	if err := manager.DeleteSubscription(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h handler) refreshEgressSubscription(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressSubscriptions(w, h)
	if !ok {
		return
	}
	refreshed, err := manager.RefreshSubscription(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription": refreshed})
}

func (h handler) listEgressNodes(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressSubscriptions(w, h)
	if !ok {
		return
	}
	nodes, err := manager.Nodes(r.Context(), r.PathValue("id"), r.URL.Query().Get("q"), r.URL.Query().Get("type"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
}

func (h handler) delayEgressNodes(w http.ResponseWriter, r *http.Request) {
	manager, ok := requireEgressSubscriptions(w, h)
	if !ok {
		return
	}
	var req struct {
		Names []string `json:"names"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	results, err := manager.Delay(r.Context(), r.PathValue("id"), req.Names)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}
