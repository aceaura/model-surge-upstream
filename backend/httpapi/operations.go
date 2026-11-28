package httpapi

import (
	"net/http"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/activity"
)

func (h handler) quota(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	// refresh=1 是管理面行内刷新钮的强制重查:先丢进程内缓存再查,
	// 否则 TTL(默认 60s)内点刷新拿到的还是旧报告,只是时间戳看着在变。
	if r.URL.Query().Get("refresh") == "1" {
		h.Quota.Forget(name)
	}
	// auto=1 是行内额度的定时轮询:账号空闲(停止查询间隔内无转发/对话
	// 请求)就不再打上游,回过缓存(含过期),报告时刻自然变老表达"已停刷";
	// 账号再来请求,下一轮自动恢复真实查询。首次加载与手动刷新不走此路。
	// stopWindow 返回负值表示账号配置了永不空闲停刷(-1),跳过短路。
	if r.URL.Query().Get("auto") == "1" && h.Activity != nil {
		if window := h.stopWindow(r, name); window >= 0 && !h.Activity.Active(name, window) {
			if report, ok := h.Quota.Cached(name); ok {
				writeJSON(w, http.StatusOK, report)
				return
			}
		}
	}
	report, err := h.Quota.Query(r.Context(), name)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// stopWindow 取账号配置的停止查询间隔(quota_settings
// stop_interval_minutes),未配置或账号不可读走默认窗口;-1 返回负值,
// 表示该账号永不因空闲停刷。
func (h handler) stopWindow(r *http.Request, name string) time.Duration {
	acc, err := h.Accounts.Get(r.Context(), name)
	if err != nil || acc.QuotaSettings == nil {
		return activity.DefaultIdleWindow
	}
	if acc.QuotaSettings.StopIntervalMinutes < 0 {
		return -1
	}
	if acc.QuotaSettings.StopIntervalMinutes == 0 {
		return activity.DefaultIdleWindow
	}
	return time.Duration(acc.QuotaSettings.StopIntervalMinutes) * time.Minute
}

func (h handler) upstreamModels(w http.ResponseWriter, r *http.Request) {
	report, err := h.UpstreamModels.List(r.Context(), r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (h handler) health(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	dbErr := h.Health.PingDB(ctx)
	body := map[string]any{
		"ready":    dbErr == nil,
		"database": dbErr == nil,
		"cache":    h.Health.CacheReady(ctx),
	}
	status := http.StatusOK
	if dbErr != nil {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, body)
}
