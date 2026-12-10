package main

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type legacyProfile struct {
	ID               string
	Name             string
	SubscriptionID   string
	SubscriptionName string
	SubscriptionURL  string
	AutoUpdate       bool
	IntervalMinutes  int
	NodeName         string
}

type migratedEndpoint struct {
	Host     string
	Port     int
	Username string
	Password string
}

// loadLegacyProfiles 直接读旧表，绝不调用 store.Open：后者会执行新版清理 schema。
// 新版清理完成后旧结构不存在，此时重跑迁移是成功 no-op。
func loadLegacyProfiles(ctx context.Context, pool *pgxpool.Pool) ([]legacyProfile, error) {
	var kindColumn, subscriptionTable bool
	if err := pool.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_schema=current_schema() AND table_name='proxy_profiles' AND column_name='kind'),
		EXISTS (SELECT 1 FROM information_schema.tables
			WHERE table_schema=current_schema() AND table_name='proxy_subscriptions')`).Scan(&kindColumn, &subscriptionTable); err != nil {
		return nil, fmt.Errorf("inspect legacy egress schema: %w", err)
	}
	if !kindColumn || !subscriptionTable {
		return []legacyProfile{}, nil
	}
	rows, err := pool.Query(ctx, `SELECT p.id, p.name, p.subscription_id,
		s.name, s.url, s.auto_update, s.interval_minutes, p.node_name
		FROM proxy_profiles p JOIN proxy_subscriptions s ON s.id=p.subscription_id
		WHERE p.kind='subscription' ORDER BY p.id`)
	if err != nil {
		return nil, fmt.Errorf("read legacy egress profiles: %w", err)
	}
	defer rows.Close()
	profiles := []legacyProfile{}
	for rows.Next() {
		var p legacyProfile
		if err := rows.Scan(&p.ID, &p.Name, &p.SubscriptionID, &p.SubscriptionName,
			&p.SubscriptionURL, &p.AutoUpdate, &p.IntervalMinutes, &p.NodeName); err != nil {
			return nil, fmt.Errorf("scan legacy egress profile: %w", err)
		}
		profiles = append(profiles, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read legacy egress profiles: %w", err)
	}
	return profiles, nil
}

// executeLoadedMigration 让 dry-run 在构造远程客户端之前返回，保证既不写 upstream，
// 也不对 ModelSurge Proxy 发起任何创建请求。
func executeLoadedMigration(ctx context.Context, pool *pgxpool.Pool, profiles []legacyProfile,
	proxyHost string, dryRun bool, remoteFactory func() (*proxyClient, error)) (int, error) {
	if dryRun || len(profiles) == 0 {
		return len(profiles), nil
	}
	remote, err := remoteFactory()
	if err != nil {
		return 0, err
	}
	return migrateLegacyProfiles(ctx, pool, remote, profiles, proxyHost)
}

// migrateLegacyProfiles 完成全部 Proxy API 操作后才开始唯一一个 upstream 事务。
// 因此任一下游失败都不会触碰 upstream 数据，账号 proxy_id 外键也始终不动。
func migrateLegacyProfiles(ctx context.Context, pool *pgxpool.Pool, remote *proxyClient,
	profiles []legacyProfile, proxyHost string) (int, error) {
	if len(profiles) == 0 {
		return 0, nil
	}
	subscriptions, err := remote.listSubscriptions(ctx)
	if err != nil {
		return 0, err
	}
	egresses, err := remote.listEgresses(ctx)
	if err != nil {
		return 0, err
	}
	subscriptionByName := make(map[string]proxySubscription, len(subscriptions))
	for _, subscription := range subscriptions {
		subscriptionByName[subscription.Name] = subscription
	}
	egressByName := make(map[string]proxyEgress, len(egresses))
	for _, item := range egresses {
		egressByName[item.Name] = item
	}

	subscriptionIDs := make(map[string]string)
	endpoints := make(map[string]migratedEndpoint, len(profiles))
	for _, profile := range profiles {
		subscriptionID, ok := subscriptionIDs[profile.SubscriptionID]
		if !ok {
			subscription, exists := subscriptionByName[profile.SubscriptionName]
			if !exists {
				subscription, err = remote.createSubscription(ctx, proxySubscription{
					Name: profile.SubscriptionName, URL: profile.SubscriptionURL,
					AutoUpdate: profile.AutoUpdate, IntervalMinutes: profile.IntervalMinutes,
				})
				if err != nil {
					return 0, err
				}
				subscriptionByName[subscription.Name] = subscription
			}
			subscriptionID = subscription.ID
			subscriptionIDs[profile.SubscriptionID] = subscriptionID
		}

		item, exists := egressByName[profile.Name]
		if !exists {
			item, err = remote.createEgress(ctx, profile.Name, subscriptionID, profile.NodeName)
			if err != nil {
				return 0, err
			}
			egressByName[item.Name] = item
		}
		rawEndpoint, err := remote.endpoint(ctx, item.ID)
		if err != nil {
			return 0, err
		}
		endpoint, err := parseSOCKSEndpoint(rawEndpoint, proxyHost)
		if err != nil {
			return 0, err
		}
		endpoints[profile.ID] = endpoint
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return 0, fmt.Errorf("begin upstream migration transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, profile := range profiles {
		endpoint := endpoints[profile.ID]
		tag, err := tx.Exec(ctx, `UPDATE proxy_profiles SET
			kind='fixed', scheme='socks5h', host=$2, port=$3, username=$4, password=$5,
			subscription_id=NULL, node_name='', listen_port=NULL, last_test=NULL, updated_at=now()
			WHERE id=$1 AND kind='subscription'`, profile.ID, endpoint.Host, endpoint.Port,
			endpoint.Username, endpoint.Password)
		if err != nil {
			return 0, fmt.Errorf("rewrite legacy profile %s: %w", profile.ID, err)
		}
		if tag.RowsAffected() != 1 {
			return 0, fmt.Errorf("rewrite legacy profile %s: profile changed during migration", profile.ID)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit upstream migration transaction: %w", err)
	}
	return len(profiles), nil
}

func parseSOCKSEndpoint(raw, overrideHost string) (migratedEndpoint, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "socks5" && u.Scheme != "socks5h") || u.Hostname() == "" {
		return migratedEndpoint{}, fmt.Errorf("ModelSurge Proxy returned an invalid SOCKS5 endpoint")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return migratedEndpoint{}, fmt.Errorf("ModelSurge Proxy returned an invalid SOCKS5 endpoint port")
	}
	host := u.Hostname()
	if strings.TrimSpace(overrideHost) != "" {
		host = strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(overrideHost), "]"), "[")
	}
	if host == "" {
		return migratedEndpoint{}, fmt.Errorf("proxy host cannot be empty")
	}
	endpoint := migratedEndpoint{Host: host, Port: port}
	if u.User != nil {
		endpoint.Username = u.User.Username()
		endpoint.Password, _ = u.User.Password()
	}
	if net.ParseIP(host) == nil && strings.ContainsAny(host, "/?#@") {
		return migratedEndpoint{}, fmt.Errorf("proxy host is invalid")
	}
	return endpoint, nil
}
