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

const profileColumns = `id, name, scheme, host, port, username, password, last_test, created_at, updated_at`
const profileInsertColumns = `id, name, scheme, host, port, username, password, last_test, created_at, updated_at`

type Repo struct {
	pool *pgxpool.Pool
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
	if p.ID == "" {
		p.ID = newID("px_")
	}
	p.Kind = KindFixed
	now := time.Now().UTC()
	p.CreatedAt, p.UpdatedAt = now, now
	lastTest, err := encodeTestResult(p.LastTest)
	if err != nil {
		return Profile{}, err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO proxy_profiles (`+profileInsertColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		p.ID, p.Name, p.Scheme, p.Host, p.Port, p.Username, p.Password,
		lastTest, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		return Profile{}, mapProfileWriteErr(err, p)
	}
	return p, nil
}

func (r *Repo) UpdateProfile(ctx context.Context, p Profile) (Profile, error) {
	existing, err := r.GetProfile(ctx, p.ID)
	if err != nil {
		return Profile{}, err
	}
	p.Kind = KindFixed
	p.LastTest = existing.LastTest
	p.CreatedAt = existing.CreatedAt
	p.UpdatedAt = time.Now().UTC()
	tag, err := r.pool.Exec(ctx, `UPDATE proxy_profiles SET
		name=$2, scheme=$3, host=$4, port=$5, username=$6, password=$7, updated_at=$8
		WHERE id=$1`, p.ID, p.Name, p.Scheme, p.Host, p.Port, p.Username, p.Password, p.UpdatedAt)
	if err != nil {
		return Profile{}, mapProfileWriteErr(err, p)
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

type scanner interface {
	Scan(dest ...any) error
}

func scanProfile(s scanner) (Profile, error) {
	var p Profile
	var raw []byte
	if err := s.Scan(&p.ID, &p.Name, &p.Scheme, &p.Host, &p.Port, &p.Username, &p.Password,
		&raw, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return Profile{}, err
	}
	p.Kind = KindFixed
	if len(raw) > 0 && string(raw) != "null" {
		var result TestResult
		if err := json.Unmarshal(raw, &result); err != nil {
			return Profile{}, err
		}
		p.LastTest = &result
	}
	return p, nil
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

func isPGCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func mapProfileWriteErr(err error, p Profile) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return apperr.New(apperr.AlreadyExists, fmt.Sprintf("proxy profile %q already exists", p.Name))
		case "23514":
			return apperr.New(apperr.InvalidRequest, "profile: 代理字段形态无效")
		}
	}
	return apperr.Wrap(apperr.StorageError, "write proxy profile", err)
}
