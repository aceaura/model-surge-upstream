package store_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-upstream/backend/internal/testenv"
)

func TestLegacyEgressCleanupIsGuardedAndIdempotent(t *testing.T) {
	s := testenv.Store(t)
	pool := s.Pool()
	ctx := context.Background()
	ddl, err := os.ReadFile("schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `
		ALTER TABLE proxy_profiles DROP CONSTRAINT proxy_profiles_fixed_shape;
		ALTER TABLE proxy_profiles ADD kind TEXT NOT NULL DEFAULT 'fixed',
			ADD subscription_id TEXT, ADD node_name TEXT NOT NULL DEFAULT '', ADD listen_port INTEGER;
		CREATE TABLE proxy_subscriptions (id TEXT PRIMARY KEY, name TEXT NOT NULL, url TEXT NOT NULL);
		INSERT INTO proxy_subscriptions VALUES ('sub_old','old','https://example.test/feed');
		INSERT INTO proxy_profiles (id,name,kind,scheme,host,port,subscription_id,node_name,listen_port)
			VALUES ('px_old','old','subscription','',0,'sub_old','node',17890);
		INSERT INTO accounts (name,provider_id,credential,proxy_id)
			VALUES ('bound','openai.global.api.standard','{}','px_old');`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(ddl)); err == nil || !strings.Contains(err.Error(), "egress-migrate") {
		t.Fatalf("unmigrated legacy rows did not block destructive cleanup: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE proxy_profiles SET kind='fixed', scheme='socks5h',
		host='proxy', port=1080, subscription_id=NULL, node_name='', listen_port=NULL WHERE id='px_old'`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := pool.Exec(ctx, string(ddl)); err != nil {
			t.Fatalf("schema cleanup pass %d: %v", i+1, err)
		}
	}
	var proxyID string
	if err := pool.QueryRow(ctx, `SELECT proxy_id FROM accounts WHERE name='bound'`).Scan(&proxyID); err != nil {
		t.Fatal(err)
	}
	if proxyID != "px_old" {
		t.Fatalf("account binding changed to %q", proxyID)
	}
	var legacyColumns int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name='proxy_profiles'
		AND column_name IN ('kind','subscription_id','node_name','listen_port')`).Scan(&legacyColumns); err != nil {
		t.Fatal(err)
	}
	if legacyColumns != 0 {
		t.Fatalf("legacy columns remain: %d", legacyColumns)
	}
}
