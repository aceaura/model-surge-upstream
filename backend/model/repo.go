package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/cache"
	"github.com/aceaura/model-surge-upstream/backend/effort"
	"github.com/aceaura/model-surge-upstream/backend/provider"
	"github.com/aceaura/model-surge-upstream/backend/strip"
)

const columns = `id, account, native_model, protocol, defaults, overrides, efforts, effort_format, effort_in, effort_off, effort_budgets, effort_enabled, strip, retry_max_attempts, enabled, created_at, updated_at, sort_order`

// AccountLookup 提供账号存在性与其 provider 规格。由上层注入，
// 避免 model 包横向依赖 account 包。
type AccountLookup func(ctx context.Context, name string) (provider.Spec, error)

type Repo struct {
	pool    *pgxpool.Pool
	cache   *cache.Cache
	account AccountLookup
}

func NewRepo(pool *pgxpool.Pool, c *cache.Cache, lookup AccountLookup) *Repo {
	return &Repo{pool: pool, cache: c, account: lookup}
}

type Input struct {
	ID          string
	Account     string
	NativeModel string
	Protocol    string
	Defaults    json.RawMessage
	Overrides   json.RawMessage
	// Efforts 原始配置：空=跟随现状（Create 落 null 自动，Update 保留旧值），
	// "null"=恢复自动，数组=显式声明。
	Efforts json.RawMessage
	// EffortFormat 写入格式：nil=跟随现状（Create 落空串=协议内置，Update
	// 保留旧值），指向空串=回内置映射，非空=显式格式（保存期校验枚举）。
	EffortFormat *string
	// EffortIn 入口格式：nil=跟随现状（Create 落空串=auto），非空=显式声明
	// （保存期归一+校验词表）。
	EffortIn *string
	// EffortOff 关思考落定：nil=跟随现状（Create 落空串=disabled）。
	EffortOff *string
	// EffortBudgets 预算覆盖原始 JSON：空=跟随现状（Create 落 {}），
	// "{}"=清空覆盖，对象=档位值→正整数（保存期校验）。
	EffortBudgets json.RawMessage
	// EffortEnabled 推理档转换总开关:false=转发面不读不写不剥离。
	EffortEnabled bool
	// Strip 清除配置原始 JSON:空=跟随现状(Create 落 [],Update 保留旧值),
	// 数组=显式点路径列表(保存期校验形态)。
	Strip json.RawMessage
	// RetryMaxAttempts 最大尝试次数（含首次）：0=跟随现状（Create 默认 3，
	// Update 保留旧值），1=关闭重试，合法范围 1..4。
	RetryMaxAttempts int
	Enabled          bool
	// NewID 改名目标（仅 Update 使用）：空=沿用 ID；非空且不同于 ID 时把
	// 记录主键改写为 NewID，同事务随迁 chat_sessions.model_id。
	// usage_logs 是历史流水，保留改名前的旧标识。
	NewID string
}

func (r *Repo) Create(ctx context.Context, in Input) (Model, error) {
	m, err := r.validate(ctx, in)
	if err != nil {
		return Model{}, err
	}
	now := time.Now().UTC()
	m.CreatedAt, m.UpdatedAt = now, now

	// 新模型排到现有手动序之后;全空库从 0 起。
	if err := r.pool.QueryRow(ctx, `SELECT COALESCE(MAX(sort_order), -1) + 1 FROM models`).Scan(&m.SortOrder); err != nil {
		return Model{}, apperr.Wrap(apperr.StorageError, "next sort_order", err)
	}

	persist := func() error {
		_, err := r.pool.Exec(ctx, `INSERT INTO models (`+columns+`)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
			m.ID, m.Account, m.NativeModel, m.Protocol,
			[]byte(m.Defaults), []byte(m.Overrides), []byte(m.Efforts),
			m.EffortFormat, m.EffortIn, m.EffortOff, []byte(marshalBudgets(m.EffortBudgets)),
			m.EffortEnabled, []byte(marshalStrip(m.Strip)), m.RetryMaxAttempts, m.Enabled, m.CreatedAt, m.UpdatedAt, m.SortOrder)
		return mapWriteErr(err, m.ID)
	}
	if err := cache.WriteThrough(ctx, r.cache, cache.ModelKey(m.ID), m, persist); err != nil {
		return Model{}, err
	}
	return m, nil
}

func (r *Repo) Get(ctx context.Context, id string) (Model, error) {
	return cache.ReadThrough(ctx, r.cache, cache.ModelKey(id), func() (Model, error) {
		row := r.pool.QueryRow(ctx, `SELECT `+columns+` FROM models WHERE id=$1`, id)
		m, err := scan(row)
		if errors.Is(err, pgx.ErrNoRows) {
			return Model{}, apperr.New(apperr.NotFound, fmt.Sprintf("model %q not found", id))
		}
		if err != nil {
			return Model{}, apperr.Wrap(apperr.StorageError, "read model", err)
		}
		return m, nil
	})
}

// List 直读 PG。account 为空表示不过滤。
func (r *Repo) List(ctx context.Context, account string) ([]Model, error) {
	query := `SELECT ` + columns + ` FROM models ORDER BY sort_order, id`
	args := []any{}
	if account != "" {
		query = `SELECT ` + columns + ` FROM models WHERE account=$1 ORDER BY sort_order, id`
		args = append(args, account)
	}
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, apperr.Wrap(apperr.StorageError, "list models", err)
	}
	defer rows.Close()

	out := []Model{}
	for rows.Next() {
		m, err := scan(rows)
		if err != nil {
			return nil, apperr.Wrap(apperr.StorageError, "scan model", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, apperr.Wrap(apperr.StorageError, "list models", err)
	}
	return out, nil
}

func (r *Repo) Update(ctx context.Context, in Input) (Model, error) {
	existing, err := r.Get(ctx, in.ID)
	if err != nil {
		return Model{}, err
	}
	if in.Account == "" {
		in.Account = existing.Account
	}
	if in.NativeModel == "" {
		in.NativeModel = existing.NativeModel
	}
	if in.Protocol == "" {
		in.Protocol = existing.Protocol
	}
	if len(in.Efforts) == 0 {
		in.Efforts = existing.Efforts
	}
	if in.EffortFormat == nil {
		in.EffortFormat = &existing.EffortFormat
	}
	if in.EffortIn == nil {
		in.EffortIn = &existing.EffortIn
	}
	if in.EffortOff == nil {
		in.EffortOff = &existing.EffortOff
	}
	if len(in.EffortBudgets) == 0 {
		in.EffortBudgets = json.RawMessage(marshalBudgets(existing.EffortBudgets))
	}
	if len(in.Strip) == 0 {
		in.Strip = json.RawMessage(marshalStrip(existing.Strip))
	}
	if in.RetryMaxAttempts == 0 {
		in.RetryMaxAttempts = existing.RetryMaxAttempts
	}
	newID := strings.TrimSpace(in.NewID)
	rename := newID != "" && newID != existing.ID
	if rename {
		in.ID = newID
	}
	m, err := r.validate(ctx, in)
	if err != nil {
		return Model{}, err
	}
	m.CreatedAt = existing.CreatedAt
	m.SortOrder = existing.SortOrder
	m.UpdatedAt = time.Now().UTC()

	persist := func() error {
		if !rename {
			tag, err := r.pool.Exec(ctx, `UPDATE models SET
				account=$2, native_model=$3, protocol=$4,
				defaults=$5, overrides=$6, efforts=$7, effort_format=$8,
				effort_in=$9, effort_off=$10, effort_budgets=$11, effort_enabled=$12,
				strip=$13, retry_max_attempts=$14, enabled=$15, updated_at=$16 WHERE id=$1`,
				m.ID, m.Account, m.NativeModel, m.Protocol,
				[]byte(m.Defaults), []byte(m.Overrides), []byte(m.Efforts),
				m.EffortFormat, m.EffortIn, m.EffortOff, []byte(marshalBudgets(m.EffortBudgets)),
				m.EffortEnabled, []byte(marshalStrip(m.Strip)), m.RetryMaxAttempts, m.Enabled, m.UpdatedAt)
			if err != nil {
				return apperr.Wrap(apperr.StorageError, "update model", err)
			}
			if tag.RowsAffected() == 0 {
				return apperr.New(apperr.NotFound, fmt.Sprintf("model %q not found", m.ID))
			}
			return nil
		}
		// 改名要动主键并随迁会话回显，单事务提交;目标 id 撞车报 AlreadyExists。
		tx, err := r.pool.Begin(ctx)
		if err != nil {
			return apperr.Wrap(apperr.StorageError, "begin tx", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		tag, err := tx.Exec(ctx, `UPDATE models SET
			id=$2, account=$3, native_model=$4, protocol=$5,
			defaults=$6, overrides=$7, efforts=$8, effort_format=$9,
			effort_in=$10, effort_off=$11, effort_budgets=$12, effort_enabled=$13,
			strip=$14, retry_max_attempts=$15, enabled=$16, updated_at=$17 WHERE id=$1`,
			existing.ID, m.ID, m.Account, m.NativeModel, m.Protocol,
			[]byte(m.Defaults), []byte(m.Overrides), []byte(m.Efforts),
			m.EffortFormat, m.EffortIn, m.EffortOff, []byte(marshalBudgets(m.EffortBudgets)),
			m.EffortEnabled, []byte(marshalStrip(m.Strip)), m.RetryMaxAttempts, m.Enabled, m.UpdatedAt)
		if err != nil {
			return mapWriteErr(err, m.ID)
		}
		if tag.RowsAffected() == 0 {
			return apperr.New(apperr.NotFound, fmt.Sprintf("model %q not found", existing.ID))
		}
		if _, err := tx.Exec(ctx,
			`UPDATE chat_sessions SET model_id=$2 WHERE model_id=$1`, existing.ID, m.ID); err != nil {
			return apperr.Wrap(apperr.StorageError, "rename model in chat sessions", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return apperr.Wrap(apperr.StorageError, "commit rename", err)
		}
		return nil
	}
	if err := cache.WriteThrough(ctx, r.cache, cache.ModelKey(m.ID), m, persist); err != nil {
		return Model{}, err
	}
	if rename {
		r.cache.Invalidate(ctx, cache.ModelKey(existing.ID))
	}
	return m, nil
}

// Reorder 按给定模型 id 顺序把 sort_order 依次写为 0..n-1,单事务提交;
// 任一 id 不存在即整批回滚报 NotFound。缓存里的 Model 带旧序号,一并失效。
func (r *Repo) Reorder(ctx context.Context, ids []string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return apperr.Wrap(apperr.StorageError, "begin tx", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for i, id := range ids {
		tag, err := tx.Exec(ctx, `UPDATE models SET sort_order=$1 WHERE id=$2`, i, id)
		if err != nil {
			return apperr.Wrap(apperr.StorageError, "reorder models", err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.New(apperr.NotFound, fmt.Sprintf("model %q not found", id))
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return apperr.Wrap(apperr.StorageError, "commit reorder", err)
	}
	keys := make([]string, 0, len(ids))
	for _, id := range ids {
		keys = append(keys, cache.ModelKey(id))
	}
	r.cache.Invalidate(ctx, keys...)
	return nil
}

// Delete 只删模型行，不影响其所属账号。
func (r *Repo) Delete(ctx context.Context, id string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM models WHERE id=$1`, id)
	if err != nil {
		return apperr.Wrap(apperr.StorageError, "delete model", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, fmt.Sprintf("model %q not found", id))
	}
	r.cache.Invalidate(ctx, cache.ModelKey(id))
	return nil
}

func (r *Repo) validate(ctx context.Context, in Input) (Model, error) {
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return Model{}, apperr.New(apperr.InvalidRequest, "model id is required")
	}
	accountName := strings.TrimSpace(in.Account)
	if accountName == "" {
		return Model{}, apperr.New(apperr.InvalidRequest, "account is required")
	}
	native := strings.TrimSpace(in.NativeModel)
	if native == "" {
		return Model{}, apperr.New(apperr.InvalidRequest, "native_model is required")
	}
	spec, err := r.account(ctx, accountName)
	if err != nil {
		return Model{}, err
	}
	if !spec.Supports(in.Protocol) {
		return Model{}, apperr.New(apperr.InvalidProtocol, fmt.Sprintf(
			"provider %q does not support protocol %q, supported: %s",
			spec.ID, in.Protocol, strings.Join(spec.Protocols, ", ")))
	}

	defaults, err := normalizeObject(in.Defaults, "defaults")
	if err != nil {
		return Model{}, err
	}
	overrides, err := normalizeObject(in.Overrides, "overrides")
	if err != nil {
		return Model{}, err
	}
	efforts, err := normalizeEfforts(in.Efforts)
	if err != nil {
		return Model{}, err
	}
	effortIn := ""
	if in.EffortIn != nil {
		effortIn = strings.TrimSpace(*in.EffortIn)
	}
	effortIn = effort.NormalizeFormat(effortIn)
	if !effort.ValidEntryFormat(effortIn) {
		return Model{}, apperr.New(apperr.InvalidRequest,
			"effort_in must be one of: auto, openai_chat, openai_responses, anthropic_effort, anthropic_budget, anthropic_adaptive, anthropic_off")
	}
	// 显式数组的形态合法性在写路径统一校验;有效列表(自动模式跟随上游
	// 声明)由能访问上游的层(httpapi/resolve)现算,仓储不拼凑。
	// effortIn 先行解析:下游 budget 格式的数字 name 是阈值,Effective
	// 的存量档号迁移须跳过(否则 1024 会被改写成上行值)。
	pairs, err := effort.Effective(efforts, nil, effortIn)
	if err != nil {
		return Model{}, err
	}
	format := ""
	if in.EffortFormat != nil {
		format = strings.TrimSpace(*in.EffortFormat)
	}
	format = effort.NormalizeFormat(format)
	if !effort.ValidFormat(format) {
		return Model{}, apperr.New(apperr.InvalidRequest,
			"effort_format must be one of: auto, openai_chat, openai_responses, anthropic_effort, anthropic_budget, anthropic_adaptive, anthropic_off, gemini_level, gemini_budget")
	}
	effortOff := ""
	if in.EffortOff != nil {
		effortOff = strings.TrimSpace(*in.EffortOff)
	}
	if !effort.ValidOff(effortOff) {
		return Model{}, apperr.New(apperr.InvalidRequest,
			"effort_off must be one of: disabled, between_tools, omit")
	}
	budgets, err := normalizeBudgets(in.EffortBudgets)
	if err != nil {
		return Model{}, err
	}
	stripPaths, err := normalizeStrip(in.Strip)
	if err != nil {
		return Model{}, err
	}
	if err := validateEffortPairs(pairs, effortIn, format, effort.Auto(efforts)); err != nil {
		return Model{}, err
	}
	retryMaxAttempts := in.RetryMaxAttempts
	if retryMaxAttempts == 0 {
		retryMaxAttempts = DefaultRetryMaxAttempts
	}
	if retryMaxAttempts < 1 || retryMaxAttempts > 4 {
		return Model{}, apperr.New(apperr.InvalidRequest, "retry_max_attempts must be between 1 and 4")
	}

	return Model{
		ID:               id,
		Account:          accountName,
		NativeModel:      native,
		Protocol:         in.Protocol,
		Defaults:         defaults,
		Overrides:        overrides,
		Efforts:          efforts,
		EffortFormat:     format,
		EffortIn:         effortIn,
		EffortOff:        effortOff,
		EffortBudgets:    budgets,
		EffortEnabled:    in.EffortEnabled,
		Strip:            stripPaths,
		RetryMaxAttempts: retryMaxAttempts,
		Enabled:          in.Enabled,
	}, nil
}

// validateEffortPairs 行式映射对的词表校验(2026-10-11):name=下游档须在
// 下游格式词表内(下游 budget 时为正整数串阈值),value=上行值须在上游
// 格式词表内(上游 budget 时为正整数串或 none);格式为 auto(词表随出站
// 协议运行时定)或 efforts 为自动模式时跳过。anthropic_off 上游恒关,
// 显式声明必须为空数组。
func validateEffortPairs(list []effort.Entry, effortIn, format string, auto bool) error {
	if auto {
		return nil
	}
	if format == effort.FormatAnthropicOff && len(list) > 0 {
		return apperr.New(apperr.InvalidRequest,
			"effort_format anthropic_off 为无档位类(思考恒关),efforts 须为空数组")
	}
	inVocab, outVocab := effort.LevelsFor(effortIn), effort.LevelsFor(format)
	for _, e := range list {
		if effortIn == effort.FormatAnthropicBudget {
			if !positiveInt(e.Name) {
				return apperr.New(apperr.InvalidRequest, fmt.Sprintf(
					"effort entry name %q must be a positive integer budget threshold (effort_in anthropic_budget)", e.Name))
			}
		} else if inVocab != nil && !inVocabList(inVocab, e.Name) {
			return apperr.New(apperr.InvalidRequest, fmt.Sprintf(
				"effort entry name %q must be one of %s (effort_in %s)", e.Name, strings.Join(inVocab, ", "), effortIn))
		}
		if format == effort.FormatAnthropicBudget || format == effort.FormatGeminiBudget {
			if !positiveInt(e.Value) && !strings.EqualFold(e.Value, "none") {
				return apperr.New(apperr.InvalidRequest, fmt.Sprintf(
					"effort entry value %q must be a positive integer budget or none (effort_format %s)", e.Value, format))
			}
		} else if outVocab != nil && !inVocabList(outVocab, e.Value) {
			return apperr.New(apperr.InvalidRequest, fmt.Sprintf(
				"effort entry value %q must be one of %s (effort_format %s)", e.Value, strings.Join(outVocab, ", "), format))
		}
	}
	return nil
}

func positiveInt(s string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	return err == nil && n > 0
}

func inVocabList(vocab []string, v string) bool {
	for _, item := range vocab {
		if strings.EqualFold(item, strings.TrimSpace(v)) {
			return true
		}
	}
	return false
}

// normalizeBudgets 校验预算覆盖 JSON:空=空 map;必须是对象且值为正整数。
func normalizeBudgets(raw json.RawMessage) (map[string]int, error) {
	out := map[string]int{}
	if len(raw) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, apperr.New(apperr.InvalidJSON, fmt.Sprintf("effort_budgets must be a json object of value->positive int: %v", err))
	}
	for k, v := range out {
		if v <= 0 {
			return nil, apperr.New(apperr.InvalidRequest, fmt.Sprintf("effort_budgets[%q] must be positive", k))
		}
	}
	return out, nil
}

// marshalBudgets 预算覆盖落库序列化;nil 落 {}。
func marshalBudgets(m map[string]int) string {
	if len(m) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// normalizeStrip 校验清除配置 JSON:空=空列表;必须是点路径字符串数组,
// 每条路径点分隔且每段非空(保存期 trim)。
func normalizeStrip(raw json.RawMessage) ([]string, error) {
	out := []string{}
	if len(raw) == 0 {
		return out, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, apperr.New(apperr.InvalidJSON,
			fmt.Sprintf("strip must be a json array of dot paths: %v", err))
	}
	for _, p := range list {
		p = strings.TrimSpace(p)
		if !strip.Valid(p) {
			return nil, apperr.New(apperr.InvalidRequest, fmt.Sprintf(
				"strip path %q must be a dot-separated path with non-empty segments (e.g. metadata.user_id)", p))
		}
		out = append(out, p)
	}
	return out, nil
}

// marshalStrip 清除配置落库序列化;空列表落 []。
func marshalStrip(paths []string) string {
	if len(paths) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(paths)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

// normalizeEfforts 把空值补成 JSON null（自动=跟随上游声明）；数组形态的
// 条目合法性在 effort.Effective 里统一校验。
func normalizeEfforts(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage(`null`), nil
	}
	s := strings.TrimSpace(string(raw))
	if s == "null" {
		return json.RawMessage(`null`), nil
	}
	if !strings.HasPrefix(s, "[") {
		return nil, apperr.New(apperr.InvalidJSON, "efforts must be a json array of {name,value} entries")
	}
	return json.RawMessage(s), nil
}

// normalizeObject 把空值补成 {}，并要求内容是 JSON object。
func normalizeObject(raw json.RawMessage, field string) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage(`{}`), nil
	}
	var probe map[string]any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, apperr.New(apperr.InvalidJSON, fmt.Sprintf("%s must be a json object: %v", field, err))
	}
	if probe == nil {
		return json.RawMessage(`{}`), nil
	}
	normalized, err := json.Marshal(probe)
	if err != nil {
		return nil, apperr.New(apperr.InvalidJSON, fmt.Sprintf("%s must be a json object", field))
	}
	return normalized, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scan(s scanner) (Model, error) {
	var (
		m         Model
		defaults  []byte
		overrides []byte
		efforts   []byte
		budgets   []byte
		stripRaw  []byte
	)
	if err := s.Scan(&m.ID, &m.Account, &m.NativeModel, &m.Protocol,
		&defaults, &overrides, &efforts, &m.EffortFormat, &m.EffortIn, &m.EffortOff,
		&budgets, &m.EffortEnabled, &stripRaw, &m.RetryMaxAttempts, &m.Enabled, &m.CreatedAt, &m.UpdatedAt, &m.SortOrder); err != nil {
		return Model{}, err
	}
	m.Defaults = json.RawMessage(defaults)
	m.Overrides = json.RawMessage(overrides)
	m.Efforts = json.RawMessage(efforts)
	m.EffortBudgets = map[string]int{}
	if len(budgets) > 0 {
		if err := json.Unmarshal(budgets, &m.EffortBudgets); err != nil {
			return Model{}, apperr.Wrap(apperr.StorageError, "parse effort_budgets", err)
		}
	}
	m.Strip = []string{}
	if len(stripRaw) > 0 {
		if err := json.Unmarshal(stripRaw, &m.Strip); err != nil {
			return Model{}, apperr.Wrap(apperr.StorageError, "parse strip", err)
		}
	}
	if len(m.Defaults) == 0 {
		m.Defaults = json.RawMessage(`{}`)
	}
	if len(m.Overrides) == 0 {
		m.Overrides = json.RawMessage(`{}`)
	}
	if len(m.Efforts) == 0 {
		m.Efforts = json.RawMessage(`null`)
	}
	return m, nil
}

func mapWriteErr(err error, id string) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return apperr.New(apperr.AlreadyExists, fmt.Sprintf("model %q already exists", id))
		case "23503":
			return apperr.New(apperr.NotFound, "referenced account does not exist")
		}
	}
	return apperr.Wrap(apperr.StorageError, "write model", err)
}
