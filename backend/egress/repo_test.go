package egress

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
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
	if _, err := pool.Exec(context.Background(), `TRUNCATE proxy_profiles, proxy_subscriptions, models, accounts CASCADE`); err != nil {
		t.Fatalf("truncate egress tables: %v", err)
	}
	return NewRepo(pool), pool
}

func fixedInput(name string) Profile {
	return Profile{Name: name, Kind: KindFixed, Scheme: "https", Host: "proxy.example.com", Port: 8443, Username: "user", Password: "initial-password"}
}

func subscriptionInput(name string) Subscription {
	return Subscription{Name: name, URL: "https://sub.example.com/feed?token=subscription-secret", AutoUpdate: true, IntervalMinutes: 1440}
}

func insertAccount(t *testing.T, pool *pgxpool.Pool, name, proxyID string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `INSERT INTO accounts (name, provider_id, credential, proxy_id)
		VALUES ($1, 'openai.global.api.standard', '{}', $2)`, name, nullString(proxyID))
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
	if !strings.HasPrefix(created.ID, "px_") || len(created.ID) != 19 || created.CreatedAt.IsZero() {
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
	if err != nil || got.Password != "initial-password" || got.Scheme != "https" {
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
	updated, err = repo.UpdateProfile(ctx, updated)
	if err != nil || updated.Password != "second-password" {
		t.Fatalf("omitted password resolved by caller was not preserved: %+v, %v", updated, err)
	}
	updated.Kind = KindSubscription
	if _, err := repo.UpdateProfile(ctx, updated); !apperr.Is(err, apperr.InvalidRequest) {
		t.Fatalf("kind mutation err = %v", err)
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
	if err != nil || updated.Password != "" {
		t.Fatalf("explicit empty password did not clear: %+v, %v", updated, err)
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

func TestProfileUniqueness(t *testing.T) {
	repo, _ := newTestRepo(t)
	ctx := context.Background()
	if _, err := repo.CreateProfile(ctx, fixedInput("duplicate")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateProfile(ctx, fixedInput("duplicate")); !apperr.Is(err, apperr.AlreadyExists) {
		t.Fatalf("duplicate name err = %v", err)
	}

	firstSub, err := repo.CreateSubscription(ctx, subscriptionInput("sub-a"))
	if err != nil {
		t.Fatal(err)
	}
	secondSub, err := repo.CreateSubscription(ctx, subscriptionInput("sub-b"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := repo.CreateProfile(ctx, Profile{Name: "node saved", Kind: KindSubscription, SubscriptionID: firstSub.ID, NodeName: "same node", ListenPort: 18000})
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.CreateProfile(ctx, Profile{Name: "different display name", Kind: KindSubscription, SubscriptionID: firstSub.ID, NodeName: "same node", ListenPort: 18001})
	if !apperr.Is(err, apperr.AlreadyExists) || !strings.Contains(err.Error(), first.ID) || !strings.Contains(err.Error(), first.Name) {
		t.Fatalf("duplicate node err = %v", err)
	}
	if _, err := repo.CreateProfile(ctx, Profile{Name: "other subscription", Kind: KindSubscription, SubscriptionID: secondSub.ID, NodeName: "same node", ListenPort: 18002}); err != nil {
		t.Fatalf("same node in another subscription: %v", err)
	}
}

func TestSubscriptionCRUDAndUpdateResults(t *testing.T) {
	repo, _ := newTestRepo(t)
	ctx := context.Background()
	created, err := repo.CreateSubscription(ctx, subscriptionInput("z-sub"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.ID, "sub_") || len(created.ID) != 20 {
		t.Fatalf("subscription id = %q", created.ID)
	}
	if _, err := repo.CreateSubscription(ctx, subscriptionInput("a-sub")); err != nil {
		t.Fatal(err)
	}
	subs, err := repo.ListSubscriptions(ctx)
	if err != nil || len(subs) != 2 || subs[0].Name != "a-sub" || subs[1].Name != "z-sub" {
		t.Fatalf("subscriptions = %+v, %v", subs, err)
	}
	if _, err := repo.CreateSubscription(ctx, subscriptionInput("z-sub")); !apperr.Is(err, apperr.AlreadyExists) {
		t.Fatalf("duplicate subscription err = %v", err)
	}
	if _, err := repo.GetSubscription(ctx, "sub_missing"); !apperr.Is(err, apperr.NotFound) {
		t.Fatalf("missing subscription err = %v", err)
	}

	created.Name = "renamed"
	created.URL = "https://new.example.com/feed?token=new-secret"
	created.AutoUpdate = false
	created.IntervalMinutes = 30
	updated, err := repo.UpdateSubscription(ctx, created)
	if err != nil || updated.URL != created.URL || updated.AutoUpdate || updated.IntervalMinutes != 30 {
		t.Fatalf("updated subscription = %+v, %v", updated, err)
	}
	okAt := time.Now().UTC()
	if err := repo.SaveUpdateResult(ctx, created.ID, 12, okAt, nil); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetSubscription(ctx, created.ID)
	if err != nil || got.NodeCount != 12 || got.UpdatedOKAt == nil || got.LastError != "" || got.LastErrorAt != nil {
		t.Fatalf("successful update = %+v, %v", got, err)
	}
	failure := errors.New("fetch " + created.URL + " failed; token=new-secret")
	if err := repo.SaveUpdateResult(ctx, created.ID, 99, time.Time{}, failure); err != nil {
		t.Fatal(err)
	}
	failed, err := repo.GetSubscription(ctx, created.ID)
	if err != nil || failed.NodeCount != 12 || failed.UpdatedOKAt == nil || !failed.UpdatedOKAt.Equal(*got.UpdatedOKAt) || failed.LastErrorAt == nil {
		t.Fatalf("failed update lost previous success: %+v, %v", failed, err)
	}
	if strings.Contains(failed.LastError, "new-secret") || strings.Contains(failed.LastError, "/feed") {
		t.Fatalf("failed update leaked URL: %q", failed.LastError)
	}
	if err := repo.SaveUpdateResult(ctx, created.ID, 15, okAt.Add(time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	recovered, err := repo.GetSubscription(ctx, created.ID)
	if err != nil || recovered.NodeCount != 15 || recovered.LastError != "" || recovered.LastErrorAt != nil {
		t.Fatalf("successful update did not clear old error: %+v, %v", recovered, err)
	}
	if err := repo.DeleteSubscription(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
}

func TestSubscriptionDeleteRefs(t *testing.T) {
	repo, pool := newTestRepo(t)
	ctx := context.Background()
	sub, err := repo.CreateSubscription(ctx, subscriptionInput("main"))
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"z-profile", "a-profile"} {
		if _, err := repo.CreateProfile(ctx, Profile{Name: name, Kind: KindSubscription, SubscriptionID: sub.ID, NodeName: name, ListenPort: 18100 + i}); err != nil {
			t.Fatal(err)
		}
	}
	refs, err := repo.SubscriptionRefs(ctx, sub.ID)
	if err != nil || !slices.Equal(refs, []string{"a-profile", "z-profile"}) {
		t.Fatalf("refs = %v, %v", refs, err)
	}
	_, directErr := pool.Exec(ctx, `DELETE FROM proxy_subscriptions WHERE id=$1`, sub.ID)
	if !isPGCode(directErr, "23503") {
		t.Fatalf("database allowed referenced subscription delete: %v", directErr)
	}
	err = repo.DeleteSubscription(ctx, sub.ID)
	var domain *apperr.Error
	if !apperr.Is(err, apperr.InUse) || !errors.As(err, &domain) || !slices.Equal(domain.Refs, refs) {
		t.Fatalf("delete error = %#v", err)
	}
}

func TestSchemaMigrationAndConstraints(t *testing.T) {
	repo, pool := newTestRepo(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `ALTER TABLE accounts DROP COLUMN proxy_id;
		DROP TABLE proxy_profiles;
		DROP TABLE proxy_subscriptions;`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (name, provider_id, credential)
		VALUES ('legacy', 'openai.global.api.standard', '{}')`); err != nil {
		t.Fatal(err)
	}
	ddl, err := os.ReadFile("../store/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := pool.Exec(ctx, string(ddl)); err != nil {
			t.Fatalf("schema execution %d: %v", i+1, err)
		}
	}
	var proxyID *string
	if err := pool.QueryRow(ctx, `SELECT proxy_id FROM accounts WHERE name='legacy'`).Scan(&proxyID); err != nil {
		t.Fatal(err)
	}
	if proxyID != nil {
		t.Fatalf("legacy proxy_id = %q, want NULL", *proxyID)
	}

	invalidRows := []Profile{
		{ID: "px_bad_fixed", Name: "bad fixed", Kind: KindFixed, Scheme: "http", Host: "", Port: 8080},
		{ID: "px_bad_sub", Name: "bad sub", Kind: KindSubscription, NodeName: "", ListenPort: 18000},
	}
	for _, p := range invalidRows {
		if p.Kind == KindSubscription {
			sub, err := repo.CreateSubscription(ctx, Subscription{Name: "shape sub", URL: "https://example.com", IntervalMinutes: 30})
			if err != nil {
				t.Fatal(err)
			}
			p.SubscriptionID = sub.ID
		}
		lastTest, _ := encodeTestResult(nil)
		_, err := pool.Exec(ctx, `INSERT INTO proxy_profiles (`+profileInsertColumns+`)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,now(),now())`,
			p.ID, p.Name, p.Kind, p.Scheme, p.Host, p.Port, p.Username, p.Password,
			nullString(p.SubscriptionID), p.NodeName, nullInt(p.ListenPort), lastTest)
		if !isPGCode(err, "23514") {
			t.Errorf("invalid %s shape err = %v", p.Kind, err)
		}
	}

	fixed, err := repo.CreateProfile(ctx, fixedInput("referenced"))
	if err != nil {
		t.Fatal(err)
	}
	insertAccount(t, pool, "bound", fixed.ID)
	_, err = pool.Exec(ctx, `DELETE FROM proxy_profiles WHERE id=$1`, fixed.ID)
	if !isPGCode(err, "23503") {
		t.Fatalf("database allowed referenced profile delete: %v", err)
	}
}

func TestAllocatePortConcurrentAndReuse(t *testing.T) {
	repo, pool := newTestRepo(t)
	ctx := context.Background()
	sub, err := repo.CreateSubscription(ctx, subscriptionInput("ports"))
	if err != nil {
		t.Fatal(err)
	}

	const count = 20
	ports := make(chan int, count)
	errs := make(chan error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tx, err := pool.Begin(ctx)
			if err != nil {
				errs <- err
				return
			}
			defer func() { _ = tx.Rollback(ctx) }()
			port, err := repo.AllocatePort(ctx, tx, 18200, 18219)
			if err == nil {
				_, err = repo.CreateProfileTx(ctx, tx, Profile{
					ID: fmt.Sprintf("px_port_%02d", i), Name: fmt.Sprintf("port-%02d", i), Kind: KindSubscription,
					SubscriptionID: sub.ID, NodeName: fmt.Sprintf("node-%02d", i), ListenPort: port,
				})
			}
			if err == nil {
				err = tx.Commit(ctx)
			}
			if err != nil {
				errs <- err
				return
			}
			ports <- port
		}(i)
	}
	wg.Wait()
	close(errs)
	close(ports)
	for err := range errs {
		t.Errorf("concurrent create: %v", err)
	}
	seen := map[int]bool{}
	var allocated []int
	for port := range ports {
		if seen[port] {
			t.Errorf("duplicate port %d", port)
		}
		seen[port] = true
		allocated = append(allocated, port)
	}
	if len(seen) != count {
		t.Fatalf("allocated %d unique ports, want %d", len(seen), count)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.AllocatePort(ctx, tx, 18200, 18219)
	_ = tx.Rollback(ctx)
	if !apperr.Is(err, apperr.InvalidRequest) {
		t.Fatalf("exhausted range err = %v", err)
	}

	slices.Sort(allocated)
	if len(allocated) == count && (allocated[0] != 18200 || allocated[count-1] != 18219) {
		t.Fatalf("allocation did not use the full range in order: %v", allocated)
	}
	reused := allocated[7]
	if _, err := pool.Exec(ctx, `DELETE FROM proxy_profiles WHERE listen_port=$1`, reused); err != nil {
		t.Fatal(err)
	}
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	port, err := repo.AllocatePort(ctx, tx, reused, reused)
	if err != nil || port != reused {
		t.Fatalf("reused port = %d, %v; want %d", port, err, reused)
	}
}
