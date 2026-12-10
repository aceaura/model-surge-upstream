package egress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

const profileColumns = `id, name, kind, scheme, host, port, username, password,
	COALESCE(subscription_id, ''), node_name, COALESCE(listen_port, 0), last_test, created_at, updated_at`

const subscriptionColumns = `id, name, url, auto_update, interval_minutes, node_count,
	updated_ok_at, last_error, last_error_at, created_at, updated_at`

type Repo struct {
	pool *pgxpool.Pool
}

type profileExec interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func NewRepo(pool *pgxpool.Pool) *Repo { return &Repo{pool: pool} }

func (r *Repo) ListProfiles(ctx context.Context) ([]Profile, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+profileColumns+` FROM proxy_profiles ORDER BY name, id`)
	if err != nil {
		return nil, apperr.Wrap(apperr.StorageError, "list proxy profiles", err)
	}
	defer rows.Close()

	out := []Profile{}
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, apperr.Wrap(apperr.StorageError, "scan proxy profile", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, apperr.Wrap(apperr.StorageError, "list proxy profiles", err)
	}
	return out, nil
}

func (r *Repo) GetProfile(ctx context.Context, id string) (Profile, error) {
	p, err := scanProfile(r.pool.QueryRow(ctx, `SELECT `+profileColumns+` FROM proxy_profiles WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", id))
	}
	if err != nil {
		return Profile{}, apperr.Wrap(apperr.StorageError, "read proxy profile", err)
	}
	return p, nil
}

func (r *Repo) CreateProfile(ctx context.Context, p Profile) (Profile, error) {
	return r.createProfile(ctx, r.pool, p)
}

func (r *Repo) CreateProfileTx(ctx context.Context, tx pgx.Tx, p Profile) (Profile, error) {
	return r.createProfile(ctx, tx, p)
}

func (r *Repo) CreateSubscriptionProfile(ctx context.Context, p Profile, minPort, maxPort int) (Profile, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Profile{}, apperr.Wrap(apperr.StorageError, "begin proxy profile creation", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	port, err := r.AllocatePort(ctx, tx, minPort, maxPort)
	if err != nil {
		return Profile{}, err
	}
	p.ListenPort = port
	created, err := r.CreateProfileTx(ctx, tx, p)
	if err != nil {
		return Profile{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Profile{}, apperr.Wrap(apperr.StorageError, "commit proxy profile creation", err)
	}
	return created, nil
}

func (r *Repo) createProfile(ctx context.Context, exec profileExec, p Profile) (Profile, error) {
	if p.ID == "" {
		p.ID = newID("px_")
	}
	now := time.Now().UTC()
	p.CreatedAt, p.UpdatedAt = now, now
	lastTest, err := encodeTestResult(p.LastTest)
	if err != nil {
		return Profile{}, err
	}
	_, err = exec.Exec(ctx, `INSERT INTO proxy_profiles (`+profileInsertColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		p.ID, p.Name, p.Kind, p.Scheme, p.Host, p.Port, p.Username, p.Password,
		nullString(p.SubscriptionID), p.NodeName, nullInt(p.ListenPort), lastTest, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		return Profile{}, r.mapProfileWriteErr(ctx, err, p)
	}
	return p, nil
}

func (r *Repo) UpdateProfile(ctx context.Context, p Profile) (Profile, error) {
	existing, err := r.GetProfile(ctx, p.ID)
	if err != nil {
		return Profile{}, err
	}
	if p.Kind != "" && p.Kind != existing.Kind {
		return Profile{}, apperr.New(apperr.InvalidRequest, "kind: 命名代理类型不可修改")
	}
	if existing.Kind == KindSubscription && p.SubscriptionID != "" && p.SubscriptionID != existing.SubscriptionID {
		return Profile{}, apperr.New(apperr.InvalidRequest, "subscription_id: 所属订阅不可修改")
	}
	p.Kind = existing.Kind
	p.SubscriptionID = existing.SubscriptionID
	p.ListenPort = existing.ListenPort
	p.LastTest = existing.LastTest
	p.CreatedAt = existing.CreatedAt
	p.UpdatedAt = time.Now().UTC()
	tag, err := r.pool.Exec(ctx, `UPDATE proxy_profiles SET
		name=$2, scheme=$3, host=$4, port=$5, username=$6, password=$7, node_name=$8, updated_at=$9
		WHERE id=$1`, p.ID, p.Name, p.Scheme, p.Host, p.Port, p.Username, p.Password, p.NodeName, p.UpdatedAt)
	if err != nil {
		return Profile{}, r.mapProfileWriteErr(ctx, err, p)
	}
	if tag.RowsAffected() == 0 {
		return Profile{}, apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", p.ID))
	}
	return p, nil
}

func (r *Repo) DeleteProfile(ctx context.Context, id string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM proxy_profiles WHERE id=$1`, id)
	if isPGCode(err, "23503") {
		refs, lookupErr := r.ProfileRefs(ctx, id)
		if lookupErr != nil {
			return lookupErr
		}
		message := "proxy profile is in use"
		if len(refs) > 0 {
			message += ": " + strings.Join(refs, ", ")
		}
		return apperr.WithRefs(apperr.New(apperr.InUse, message), refs)
	}
	if err != nil {
		return apperr.Wrap(apperr.StorageError, "delete proxy profile", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", id))
	}
	return nil
}

func (r *Repo) ProfileRefs(ctx context.Context, id string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT name FROM accounts WHERE proxy_id=$1 ORDER BY name`, id)
	if err != nil {
		return nil, apperr.Wrap(apperr.StorageError, "list proxy profile refs", err)
	}
	defer rows.Close()
	return scanStrings(rows, "list proxy profile refs")
}

func (r *Repo) AccountCounts(ctx context.Context) (map[string]int, error) {
	rows, err := r.pool.Query(ctx, `SELECT proxy_id, count(*) FROM accounts WHERE proxy_id IS NOT NULL GROUP BY proxy_id`)
	if err != nil {
		return nil, apperr.Wrap(apperr.StorageError, "count proxy profile refs", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, apperr.Wrap(apperr.StorageError, "scan proxy profile ref count", err)
		}
		out[id] = count
	}
	if err := rows.Err(); err != nil {
		return nil, apperr.Wrap(apperr.StorageError, "count proxy profile refs", err)
	}
	return out, nil
}

func (r *Repo) SaveTestResult(ctx context.Context, id string, result TestResult) error {
	if result.Error != "" {
		p, err := r.GetProfile(ctx, id)
		if err != nil {
			return err
		}
		result.Error = RedactText(result.Error, p.Password)
	}
	raw, err := encodeTestResult(&result)
	if err != nil {
		return err
	}
	tag, err := r.pool.Exec(ctx, `UPDATE proxy_profiles SET last_test=$2 WHERE id=$1`, id, raw)
	if err != nil {
		return apperr.Wrap(apperr.StorageError, "save proxy test result", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", id))
	}
	return nil
}

func (r *Repo) AllocatePort(ctx context.Context, tx pgx.Tx, min, max int) (int, error) {
	if min < 1 || max > 65535 || min > max {
		return 0, apperr.New(apperr.InvalidRequest, "port_range: 端口区间无效")
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(1919250477)`); err != nil {
		return 0, apperr.Wrap(apperr.StorageError, "lock proxy port allocation", err)
	}
	var port int
	err := tx.QueryRow(ctx, `SELECT candidate FROM generate_series($1::int, $2::int) AS candidate
		WHERE NOT EXISTS (SELECT 1 FROM proxy_profiles WHERE listen_port=candidate)
		ORDER BY candidate LIMIT 1`, min, max).Scan(&port)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, apperr.New(apperr.InvalidRequest, "listen_port: 端口区间已耗尽")
	}
	if err != nil {
		return 0, apperr.Wrap(apperr.StorageError, "allocate proxy listener port", err)
	}
	return port, nil
}

func (r *Repo) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+subscriptionColumns+` FROM proxy_subscriptions ORDER BY name, id`)
	if err != nil {
		return nil, apperr.Wrap(apperr.StorageError, "list proxy subscriptions", err)
	}
	defer rows.Close()
	out := []Subscription{}
	for rows.Next() {
		s, err := scanSubscription(rows)
		if err != nil {
			return nil, apperr.Wrap(apperr.StorageError, "scan proxy subscription", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, apperr.Wrap(apperr.StorageError, "list proxy subscriptions", err)
	}
	return out, nil
}

func (r *Repo) GetSubscription(ctx context.Context, id string) (Subscription, error) {
	s, err := scanSubscription(r.pool.QueryRow(ctx, `SELECT `+subscriptionColumns+` FROM proxy_subscriptions WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, apperr.New(apperr.NotFound, fmt.Sprintf("proxy subscription %q not found", id))
	}
	if err != nil {
		return Subscription{}, apperr.Wrap(apperr.StorageError, "read proxy subscription", err)
	}
	return s, nil
}

func (r *Repo) CreateSubscription(ctx context.Context, s Subscription) (Subscription, error) {
	if s.ID == "" {
		s.ID = newID("sub_")
	}
	now := time.Now().UTC()
	s.CreatedAt, s.UpdatedAt = now, now
	_, err := r.pool.Exec(ctx, `INSERT INTO proxy_subscriptions (`+subscriptionInsertColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		s.ID, s.Name, s.URL, s.AutoUpdate, s.IntervalMinutes, s.NodeCount, s.UpdatedOKAt,
		s.LastError, s.LastErrorAt, s.CreatedAt, s.UpdatedAt)
	if err != nil {
		return Subscription{}, mapSubscriptionWriteErr(err, s)
	}
	return s, nil
}

func (r *Repo) UpdateSubscription(ctx context.Context, s Subscription) (Subscription, error) {
	existing, err := r.GetSubscription(ctx, s.ID)
	if err != nil {
		return Subscription{}, err
	}
	s.NodeCount = existing.NodeCount
	s.UpdatedOKAt = existing.UpdatedOKAt
	s.LastError = existing.LastError
	s.LastErrorAt = existing.LastErrorAt
	s.CreatedAt = existing.CreatedAt
	s.UpdatedAt = time.Now().UTC()
	tag, err := r.pool.Exec(ctx, `UPDATE proxy_subscriptions SET
		name=$2, url=$3, auto_update=$4, interval_minutes=$5, updated_at=$6 WHERE id=$1`,
		s.ID, s.Name, s.URL, s.AutoUpdate, s.IntervalMinutes, s.UpdatedAt)
	if err != nil {
		return Subscription{}, mapSubscriptionWriteErr(err, s)
	}
	if tag.RowsAffected() == 0 {
		return Subscription{}, apperr.New(apperr.NotFound, fmt.Sprintf("proxy subscription %q not found", s.ID))
	}
	return s, nil
}

func (r *Repo) DeleteSubscription(ctx context.Context, id string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM proxy_subscriptions WHERE id=$1`, id)
	if isPGCode(err, "23503") {
		refs, lookupErr := r.SubscriptionRefs(ctx, id)
		if lookupErr != nil {
			return lookupErr
		}
		message := "proxy subscription is in use"
		if len(refs) > 0 {
			message += ": " + strings.Join(refs, ", ")
		}
		return apperr.WithRefs(apperr.New(apperr.InUse, message), refs)
	}
	if err != nil {
		return apperr.Wrap(apperr.StorageError, "delete proxy subscription", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, fmt.Sprintf("proxy subscription %q not found", id))
	}
	return nil
}

func (r *Repo) SubscriptionRefs(ctx context.Context, id string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT name FROM proxy_profiles WHERE subscription_id=$1 ORDER BY name`, id)
	if err != nil {
		return nil, apperr.Wrap(apperr.StorageError, "list proxy subscription refs", err)
	}
	defer rows.Close()
	return scanStrings(rows, "list proxy subscription refs")
}

func (r *Repo) SaveUpdateResult(ctx context.Context, id string, nodeCount int, okAt time.Time, updateErr error) error {
	if updateErr == nil {
		if okAt.IsZero() {
			okAt = time.Now().UTC()
		}
		tag, err := r.pool.Exec(ctx, `UPDATE proxy_subscriptions SET
			node_count=$2, updated_ok_at=$3, last_error='', last_error_at=NULL WHERE id=$1`, id, nodeCount, okAt)
		if err != nil {
			return apperr.Wrap(apperr.StorageError, "save proxy subscription update", err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.New(apperr.NotFound, fmt.Sprintf("proxy subscription %q not found", id))
		}
		return nil
	}
	s, err := r.GetSubscription(ctx, id)
	if err != nil {
		return err
	}
	message := RedactError(updateErr, s.URL)
	tag, err := r.pool.Exec(ctx, `UPDATE proxy_subscriptions SET last_error=$2, last_error_at=$3 WHERE id=$1`,
		id, message, time.Now().UTC())
	if err != nil {
		return apperr.Wrap(apperr.StorageError, "save proxy subscription error", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, fmt.Sprintf("proxy subscription %q not found", id))
	}
	return nil
}

const profileInsertColumns = `id, name, kind, scheme, host, port, username, password,
	subscription_id, node_name, listen_port, last_test, created_at, updated_at`

const subscriptionInsertColumns = `id, name, url, auto_update, interval_minutes, node_count,
	updated_ok_at, last_error, last_error_at, created_at, updated_at`

type scanner interface {
	Scan(dest ...any) error
}

func scanProfile(s scanner) (Profile, error) {
	var p Profile
	var raw []byte
	if err := s.Scan(&p.ID, &p.Name, &p.Kind, &p.Scheme, &p.Host, &p.Port, &p.Username, &p.Password,
		&p.SubscriptionID, &p.NodeName, &p.ListenPort, &raw, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return Profile{}, err
	}
	if len(raw) > 0 && string(raw) != "null" {
		var result TestResult
		if err := json.Unmarshal(raw, &result); err != nil {
			return Profile{}, err
		}
		p.LastTest = &result
	}
	return p, nil
}

func scanSubscription(s scanner) (Subscription, error) {
	var out Subscription
	err := s.Scan(&out.ID, &out.Name, &out.URL, &out.AutoUpdate, &out.IntervalMinutes, &out.NodeCount,
		&out.UpdatedOKAt, &out.LastError, &out.LastErrorAt, &out.CreatedAt, &out.UpdatedAt)
	return out, err
}

func scanStrings(rows pgx.Rows, operation string) ([]string, error) {
	out := []string{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, apperr.Wrap(apperr.StorageError, operation, err)
		}
		out = append(out, value)
	}
	if err := rows.Err(); err != nil {
		return nil, apperr.Wrap(apperr.StorageError, operation, err)
	}
	return out, nil
}

func encodeTestResult(result *TestResult) (any, error) {
	if result == nil {
		return nil, nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, apperr.Wrap(apperr.InvalidJSON, "encode proxy test result", err)
	}
	return raw, nil
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullInt(value int) any {
	if value == 0 {
		return nil
	}
	return value
}

func isPGCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func (r *Repo) mapProfileWriteErr(ctx context.Context, err error, p Profile) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			if pgErr.ConstraintName == "proxy_profiles_sub_node_idx" {
				var existing Profile
				existing, lookupErr := scanProfile(r.pool.QueryRow(ctx, `SELECT `+profileColumns+`
					FROM proxy_profiles WHERE subscription_id=$1 AND node_name=$2 AND kind='subscription'`, p.SubscriptionID, p.NodeName))
				if lookupErr == nil {
					return apperr.New(apperr.AlreadyExists, fmt.Sprintf("节点已保存为代理 %s (%s)", existing.ID, existing.Name))
				}
			}
			return apperr.New(apperr.AlreadyExists, fmt.Sprintf("proxy profile %q already exists", p.Name))
		case "23503":
			return apperr.New(apperr.InvalidRequest, "subscription_id: 订阅不存在")
		case "23514":
			return apperr.New(apperr.InvalidRequest, "profile: 代理字段形态无效")
		}
	}
	return apperr.Wrap(apperr.StorageError, "write proxy profile", err)
}

func mapSubscriptionWriteErr(err error, s Subscription) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return apperr.New(apperr.AlreadyExists, fmt.Sprintf("proxy subscription %q already exists", s.Name))
		case "23514":
			return apperr.New(apperr.InvalidRequest, "interval_minutes: 必须在 30–10080 分钟范围内")
		}
	}
	return apperr.Wrap(apperr.StorageError, "write proxy subscription", err)
}
