// Command egress-migrate 将旧版内嵌订阅出口迁移到独立的 ModelSurge Proxy。
// 必须先于新版 server 启动运行：新版 schema 会拒绝清理仍含订阅行的旧表。
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-upstream/backend/egress"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("egress migration: %s", egress.RedactError(err, os.Getenv("MSU_PG_DSN"), os.Getenv("MSP_ADMIN_KEY")))
	}
}

func run() error {
	var dsn, proxyURL, proxyKey, proxyHost string
	var dryRun bool
	flag.StringVar(&dsn, "dsn", os.Getenv("MSU_PG_DSN"), "upstream PostgreSQL DSN (or MSU_PG_DSN)")
	flag.StringVar(&proxyURL, "proxy-url", os.Getenv("MSP_PROXY_URL"), "ModelSurge Proxy base URL (or MSP_PROXY_URL)")
	flag.StringVar(&proxyKey, "proxy-key", os.Getenv("MSP_ADMIN_KEY"), "ModelSurge Proxy admin key (or MSP_ADMIN_KEY)")
	flag.StringVar(&proxyHost, "proxy-host", "", "override the hostname in imported endpoints")
	flag.StringVar(&proxyHost, "host", "", "alias for --proxy-host")
	flag.BoolVar(&dryRun, "dry-run", false, "report legacy profiles without changing upstream or ModelSurge Proxy")
	flag.Parse()
	if strings.TrimSpace(dsn) == "" {
		return fmt.Errorf("--dsn or MSU_PG_DSN is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return fmt.Errorf("configure upstream database: %w", err)
	}
	defer pool.Close()

	legacy, err := loadLegacyProfiles(ctx, pool)
	if err != nil {
		return err
	}
	if len(legacy) == 0 {
		log.Printf("egress migration: no legacy subscription profiles; nothing to do")
		return nil
	}
	migrated, err := executeLoadedMigration(ctx, pool, legacy, proxyHost, dryRun, func() (*proxyClient, error) {
		if strings.TrimSpace(proxyURL) == "" || strings.TrimSpace(proxyKey) == "" {
			return nil, fmt.Errorf("--proxy-url and --proxy-key (or MSP_PROXY_URL/MSP_ADMIN_KEY) are required")
		}
		return newProxyClient(proxyURL, proxyKey)
	})
	if err != nil {
		return fmt.Errorf("%s", egress.RedactText(err.Error(), proxyKey))
	}
	if dryRun {
		log.Printf("egress migration: dry run found %d legacy subscription profiles; no changes made", migrated)
		return nil
	}
	log.Printf("egress migration: migrated %d profiles in one upstream transaction; account proxy_id bindings preserved", migrated)
	return nil
}
