package egress

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
	"github.com/aceaura/model-surge-upstream/backend/internal/testenv"
)

func newTestRepo(t *testing.T) (*Repo, *pgxpool.Pool) {
	t.Helper()
	s := testenv.Store(t)
	pool := s.Pool()
	if _, err := pool.Exec(context.Background(), `TRUNCATE proxy_profiles, models, accounts CASCADE`); err != nil {
		t.Fatalf("truncate egress tables: %v", err)
	}
	return NewRepo(pool), pool
}

func fixedInput(name string) Profile {
	return Profile{Name: name, Kind: KindFixed, Scheme: "https", Host: "proxy.example.com", Port: 8443, Username: "user", Password: "initial-password"}
}

func insertAccount(t *testing.T, pool *pgxpool.Pool, name, proxyID string) {
	t.Helper()
	var binding any
	if proxyID != "" {
		binding = proxyID
	}
	_, err := pool.Exec(context.Background(), `INSERT INTO accounts (name, provider_id, credential, proxy_id)
		VALUES ($1, 'openai.global.api.standard', '{}', $2)`, name, binding)
	if err != nil {
		t.Fatalf("insert account: %v", err)
	}
}

func TestProfileCRUD(t *testing.T) {
	repo, pool := newTestRepo(t)
	ctx := context.Background()
	created, err := repo.CreateProfile(ctx, fixedInput("z-proxy"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.ID, "px_") || len(created.ID) != 19 || created.CreatedAt.IsZero() || created.Kind != KindFixed {
		t.Fatalf("created = %+v", created)
	}
	if _, err := repo.CreateProfile(ctx, fixedInput("a-proxy")); err != nil {
		t.Fatal(err)
	}
	profiles, err := repo.ListProfiles(ctx)
	if err != nil || len(profiles) != 2 || profiles[0].Name != "a-proxy" || profiles[1].Name != "z-proxy" {
		t.Fatalf("profiles = %+v, %v", profiles, err)
	}
	got, err := repo.GetProfile(ctx, created.ID)
	if err != nil || got.Password != "initial-password" || got.Scheme != "https" || got.Kind != KindFixed {
		t.Fatalf("GetProfile = %+v, %v", got, err)
	}
	if _, err := repo.GetProfile(ctx, "px_missing"); !apperr.Is(err, apperr.NotFound) {
		t.Fatalf("missing profile err = %v", err)
	}

	created.Name = "renamed"
	created.Password = "second-password"
	updated, err := repo.UpdateProfile(ctx, created)
	if err != nil || updated.Password != "second-password" || !updated.CreatedAt.Equal(got.CreatedAt) {
		t.Fatalf("UpdateProfile = %+v, %v", updated, err)
	}
	result := TestResult{At: time.Now().UTC(), OK: false, LatencyMS: 12, Error: "password=second-password"}
	if err := repo.SaveTestResult(ctx, created.ID, result); err != nil {
		t.Fatal(err)
	}
	got, err = repo.GetProfile(ctx, created.ID)
	if err != nil || got.LastTest == nil || got.LastTest.Error != "password=***" {
		t.Fatalf("test result = %+v, %v", got.LastTest, err)
	}
	updated = got
	updated.Password = ""
	updated, err = repo.UpdateProfile(ctx, updated)
	if err != nil || updated.Password != "" || updated.LastTest == nil {
		t.Fatalf("explicit empty password or test preservation failed: %+v, %v", updated, err)
	}

	insertAccount(t, pool, "z-account", created.ID)
	insertAccount(t, pool, "a-account", created.ID)
	insertAccount(t, pool, "direct", "")
	refs, err := repo.ProfileRefs(ctx, created.ID)
	if err != nil || !slices.Equal(refs, []string{"a-account", "z-account"}) {
		t.Fatalf("refs = %v, %v", refs, err)
	}
	counts, err := repo.AccountCounts(ctx)
	if err != nil || counts[created.ID] != 2 || len(counts) != 1 {
		t.Fatalf("counts = %v, %v", counts, err)
	}
	if err := repo.DeleteProfile(ctx, created.ID); !apperr.Is(err, apperr.InUse) {
		t.Fatalf("delete referenced profile err = %v", err)
	} else {
		var domain *apperr.Error
		if !errors.As(err, &domain) || !slices.Equal(domain.Refs, refs) {
			t.Fatalf("delete refs = %v", domain)
		}
	}
	if _, err := pool.Exec(ctx, `DELETE FROM accounts WHERE proxy_id=$1`, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteProfile(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteProfile(ctx, created.ID); !apperr.Is(err, apperr.NotFound) {
		t.Fatalf("delete missing err = %v", err)
	}
}

func TestProfileUniquenessAndFixedShape(t *testing.T) {
	repo, pool := newTestRepo(t)
	ctx := context.Background()
	if _, err := repo.CreateProfile(ctx, fixedInput("duplicate")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateProfile(ctx, fixedInput("duplicate")); !apperr.Is(err, apperr.AlreadyExists) {
		t.Fatalf("duplicate name err = %v", err)
	}
	_, err := pool.Exec(ctx, `INSERT INTO proxy_profiles
		(id,name,scheme,host,port) VALUES ('px_bad','bad','subscription','example.com',1080)`)
	if err == nil {
		t.Fatal("database accepted a non-fixed proxy scheme")
	}
}
