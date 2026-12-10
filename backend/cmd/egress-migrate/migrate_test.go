package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-upstream/backend/internal/testenv"
)

func TestMigrationDryRunIdempotenceAndAccountBindings(t *testing.T) {
	pool := seedLegacyDatabase(t, 2)
	ctx := context.Background()
	remote := newMigrationProxy(t, http.StatusCreated)
	profiles, err := loadLegacyProfiles(ctx, pool)
	if err != nil || len(profiles) != 2 {
		t.Fatalf("legacy profiles=%d err=%v", len(profiles), err)
	}
	factoryCalls := 0
	factory := func() (*proxyClient, error) {
		factoryCalls++
		return newProxyClient(remote.server.URL, "proxy-secret")
	}
	count, err := executeLoadedMigration(ctx, pool, profiles, "", true, factory)
	if err != nil || count != 2 || factoryCalls != 0 || remote.postCount() != 0 {
		t.Fatalf("dry run count=%d factories=%d posts=%d err=%v", count, factoryCalls, remote.postCount(), err)
	}
	assertLegacyKind(t, pool, "px_old_1", "subscription")

	count, err = executeLoadedMigration(ctx, pool, profiles, "proxy.example.com", false, factory)
	if err != nil || count != 2 {
		t.Fatalf("migration count=%d err=%v", count, err)
	}
	for _, id := range []string{"px_old_1", "px_old_2"} {
		var kind, scheme, host, username, password, subscriptionID, nodeName string
		var port int
		var listenPort *int
		if err := pool.QueryRow(ctx, `SELECT kind,scheme,host,port,username,password,
			COALESCE(subscription_id,''),node_name,listen_port FROM proxy_profiles WHERE id=$1`, id).
			Scan(&kind, &scheme, &host, &port, &username, &password, &subscriptionID, &nodeName, &listenPort); err != nil {
			t.Fatal(err)
		}
		if kind != "fixed" || scheme != "socks5h" || host != "proxy.example.com" || port != 19080 ||
			username != "endpoint-user" || password != "endpoint-pass" || subscriptionID != "" || nodeName != "" || listenPort != nil {
			t.Fatalf("migrated profile %s: kind=%s scheme=%s host=%s port=%d user=%s subscription=%s node=%s listen=%v",
				id, kind, scheme, host, port, username, subscriptionID, nodeName, listenPort)
		}
	}
	var boundID string
	if err := pool.QueryRow(ctx, `SELECT proxy_id FROM accounts WHERE name='bound'`).Scan(&boundID); err != nil {
		t.Fatal(err)
	}
	if boundID != "px_old_1" {
		t.Fatalf("account proxy_id changed to %q", boundID)
	}
	posts := remote.postCount()
	remaining, err := loadLegacyProfiles(ctx, pool)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining legacy=%d err=%v", len(remaining), err)
	}
	count, err = executeLoadedMigration(ctx, pool, remaining, "", false, factory)
	if err != nil || count != 0 || remote.postCount() != posts {
		t.Fatalf("idempotent rerun count=%d posts=%d/%d err=%v", count, remote.postCount(), posts, err)
	}

	ddl, err := os.ReadFile("../../store/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(ddl)); err != nil {
		t.Fatalf("post-migration schema cleanup: %v", err)
	}
	remaining, err = loadLegacyProfiles(ctx, pool)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("post-cleanup rerun legacy=%d err=%v", len(remaining), err)
	}
}

func TestMigrationProxyFailureLeavesUpstreamUnchangedAndRedacts(t *testing.T) {
	pool := seedLegacyDatabase(t, 1)
	remote := newMigrationProxy(t, http.StatusInternalServerError)
	profiles, err := loadLegacyProfiles(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	remoteClient, err := newProxyClient(remote.server.URL, "proxy-secret")
	if err != nil {
		t.Fatal(err)
	}
	_, err = migrateLegacyProfiles(context.Background(), pool, remoteClient, profiles, "")
	if err == nil {
		t.Fatal("expected proxy failure")
	}
	if strings.Contains(err.Error(), "proxy-secret") || strings.Contains(err.Error(), "downstream-secret") {
		t.Fatalf("migration error leaked a secret: %v", err)
	}
	assertLegacyKind(t, pool, "px_old_1", "subscription")
}

func TestParseSOCKSEndpoint(t *testing.T) {
	endpoint, err := parseSOCKSEndpoint("socks5://u:p@[2001:db8::1]:1080", "proxy.example.com")
	if err != nil || endpoint.Host != "proxy.example.com" || endpoint.Port != 1080 || endpoint.Username != "u" || endpoint.Password != "p" {
		t.Fatalf("endpoint=%+v err=%v", endpoint, err)
	}
	if _, err := parseSOCKSEndpoint("http://u:p@example.com:8080", ""); err == nil || strings.Contains(err.Error(), "u:p") {
		t.Fatalf("invalid endpoint error=%v", err)
	}
}

func assertLegacyKind(t *testing.T, pool *pgxpool.Pool, id, want string) {
	t.Helper()
	var kind string
	if err := pool.QueryRow(context.Background(), `SELECT kind FROM proxy_profiles WHERE id=$1`, id).Scan(&kind); err != nil {
		t.Fatal(err)
	}
	if kind != want {
		t.Fatalf("profile %s kind=%q want %q", id, kind, want)
	}
}

func seedLegacyDatabase(t *testing.T, profileCount int) *pgxpool.Pool {
	t.Helper()
	s := testenv.Store(t)
	pool := s.Pool()
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DO $$ BEGIN
			EXECUTE 'DROP SCHEMA ' || quote_ident(current_schema()) || ' CASCADE';
		END $$;`)
	})
	if _, err := pool.Exec(ctx, `TRUNCATE proxy_profiles,models,accounts CASCADE`); err != nil {
		t.Fatal(err)
	}
	_, err := pool.Exec(ctx, `
		ALTER TABLE proxy_profiles DROP CONSTRAINT proxy_profiles_fixed_shape;
		ALTER TABLE proxy_profiles ADD kind TEXT NOT NULL DEFAULT 'fixed',
			ADD subscription_id TEXT, ADD node_name TEXT NOT NULL DEFAULT '', ADD listen_port INTEGER;
		CREATE TABLE proxy_subscriptions (
			id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, url TEXT NOT NULL,
			auto_update BOOLEAN NOT NULL, interval_minutes INTEGER NOT NULL);
		INSERT INTO proxy_subscriptions VALUES
			('sub_old','legacy-sub','https://sub.example.test/feed?token=legacy-secret',true,1440);
		INSERT INTO accounts (name,provider_id,credential,proxy_id)
			VALUES ('bound','openai.global.api.standard','{}',NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= profileCount; i++ {
		id := fmt.Sprintf("px_old_%d", i)
		if _, err := pool.Exec(ctx, `INSERT INTO proxy_profiles
			(id,name,kind,scheme,host,port,subscription_id,node_name,listen_port)
			VALUES ($1,$2,'subscription','','',0,'sub_old',$3,$4)`, id, "legacy-"+id, "node-"+id, 17890+i); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE accounts SET proxy_id='px_old_1' WHERE name='bound'`); err != nil {
		t.Fatal(err)
	}
	return pool
}

type migrationProxy struct {
	server *httptest.Server
	mu     sync.Mutex
	posts  int
}

func newMigrationProxy(t *testing.T, postStatus int) *migrationProxy {
	t.Helper()
	state := &migrationProxy{}
	state.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer proxy-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/admin/subscriptions":
			_, _ = fmt.Fprint(w, `{"subscriptions":[]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/admin/egresses":
			_, _ = fmt.Fprint(w, `{"egresses":[]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/admin/subscriptions":
			state.mu.Lock()
			state.posts++
			state.mu.Unlock()
			w.WriteHeader(postStatus)
			if postStatus >= 300 {
				_, _ = fmt.Fprint(w, `{"error":"downstream-secret"}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"subscription":{"id":"sub_remote","name":"legacy-sub"}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/admin/egresses":
			state.mu.Lock()
			state.posts++
			state.mu.Unlock()
			w.WriteHeader(postStatus)
			_, _ = fmt.Fprint(w, `{"egress":{"id":"eg_remote","name":"legacy","subscription_id":"sub_remote"}}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/endpoint"):
			if r.URL.Query().Get("reveal") != "true" {
				t.Error("endpoint request did not reveal credentials")
			}
			_, _ = fmt.Fprint(w, `{"http_url":"http://endpoint-user:endpoint-pass@127.0.0.1:19080","socks5_url":"socks5://endpoint-user:endpoint-pass@127.0.0.1:19080"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(state.server.Close)
	return state
}

func (p *migrationProxy) postCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.posts
}

func TestMigrationProxyRequestUsesBearerAndRevealsEndpoint(t *testing.T) {
	remote := newMigrationProxy(t, http.StatusCreated)
	client, err := newProxyClient(remote.server.URL, "proxy-secret")
	if err != nil {
		t.Fatal(err)
	}
	var input proxySubscription
	if err := json.Unmarshal([]byte(`{"name":"unused"}`), &input); err != nil {
		t.Fatal(err)
	}
	if _, err := client.listSubscriptions(context.Background()); err != nil {
		t.Fatal(err)
	}
}
