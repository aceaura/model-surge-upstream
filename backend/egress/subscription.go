package egress

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

type SubscriptionPatch struct {
	Name            string
	URL             *string
	AutoUpdate      bool
	IntervalMinutes int
}

type NodeProfilePatch struct {
	Name           string
	SubscriptionID string
	NodeName       string
}

type DelayResult struct {
	LatencyMS *int   `json:"latency_ms,omitempty"`
	Timeout   bool   `json:"timeout"`
	Error     string `json:"error,omitempty"`
}

type subscriptionStore interface {
	ProfileStore
	GetSubscription(context.Context, string) (Subscription, error)
	CreateSubscription(context.Context, Subscription) (Subscription, error)
	UpdateSubscription(context.Context, Subscription) (Subscription, error)
	DeleteSubscription(context.Context, string) error
	SubscriptionRefs(context.Context, string) ([]string, error)
	SaveUpdateResult(context.Context, string, int, time.Time, error) error
	CreateSubscriptionProfile(context.Context, Profile, int, int) (Profile, error)
}

type subscriptionCore interface {
	CoreState
	Apply(context.Context, Desired) error
	Provider(context.Context, string) (ProviderInfo, error)
	RefreshProvider(context.Context, string) (ProviderInfo, error)
	Delay(context.Context, string, string, string, time.Duration) (int, error)
	PortRange() (int, int)
}

func (s *Service) subscriptionBackend() (subscriptionStore, subscriptionCore, error) {
	store, ok := s.repo.(subscriptionStore)
	if !ok {
		return nil, nil, apperr.New(apperr.StorageError, "egress subscription store is not configured")
	}
	s.mu.RLock()
	core := s.core
	s.mu.RUnlock()
	backend, ok := core.(subscriptionCore)
	if !ok {
		return nil, nil, apperr.New(apperr.EgressUnavailable, "Mihomo 核心未接入")
	}
	return store, backend, nil
}

func desired(ctx context.Context, store subscriptionStore) (Desired, error) {
	subscriptions, err := store.ListSubscriptions(ctx)
	if err != nil {
		return Desired{}, err
	}
	profiles, err := store.ListProfiles(ctx)
	if err != nil {
		return Desired{}, err
	}
	return Desired{Subscriptions: subscriptions, Profiles: profiles}, nil
}

func applyDesired(ctx context.Context, store subscriptionStore, core subscriptionCore) error {
	d, err := desired(ctx, store)
	if err != nil {
		return err
	}
	return core.Apply(ctx, d)
}

func (s *Service) ListSubscriptions(ctx context.Context) ([]SubscriptionView, error) {
	store, _, err := s.subscriptionBackend()
	if err != nil {
		return nil, err
	}
	subscriptions, err := store.ListSubscriptions(ctx)
	if err != nil {
		return nil, err
	}
	subs := make(map[string]Subscription, len(subscriptions))
	views := make([]SubscriptionView, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		subs[subscription.ID] = subscription
		views = append(views, subscription.View())
	}
	s.mu.Lock()
	s.subs = subs
	s.mu.Unlock()
	sort.SliceStable(views, func(i, j int) bool {
		if views[i].Name == views[j].Name {
			return views[i].ID < views[j].ID
		}
		return views[i].Name < views[j].Name
	})
	return views, nil
}

func (s *Service) GetSubscription(ctx context.Context, id string) (SubscriptionView, error) {
	store, _, err := s.subscriptionBackend()
	if err != nil {
		return SubscriptionView{}, err
	}
	subscription, err := store.GetSubscription(ctx, id)
	if err != nil {
		return SubscriptionView{}, err
	}
	return subscription.View(), nil
}

func (s *Service) CreateSubscription(ctx context.Context, subscription Subscription) (SubscriptionView, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	store, core, err := s.subscriptionBackend()
	if err != nil {
		return SubscriptionView{}, err
	}
	subscription.Name = strings.TrimSpace(subscription.Name)
	if subscription.IntervalMinutes == 0 {
		subscription.IntervalMinutes = 1440
	}
	if err := ValidateSubscription(subscription); err != nil {
		return SubscriptionView{}, err
	}
	created, err := store.CreateSubscription(ctx, subscription)
	if err != nil {
		return SubscriptionView{}, err
	}
	fail := func(cause error) (SubscriptionView, error) {
		rollbackErr := store.DeleteSubscription(ctx, created.ID)
		if applyErr := applyDesired(ctx, store, core); applyErr != nil {
			rollbackErr = errors.Join(rollbackErr, applyErr)
		}
		combined := fmt.Errorf("%w; rollback: %v", cause, rollbackErr)
		return SubscriptionView{}, apperr.New(apperr.InvalidRequest, RedactError(combined, created.URL))
	}
	if err := applyDesired(ctx, store, core); err != nil {
		return fail(err)
	}
	provider, err := core.RefreshProvider(ctx, created.ID)
	if err != nil {
		return fail(err)
	}
	if len(provider.Nodes) == 0 {
		return fail(errors.New("订阅无可用节点"))
	}
	created = successfulSubscriptionUpdate(created, provider)
	if err := store.SaveUpdateResult(ctx, created.ID, created.NodeCount, *created.UpdatedOKAt, nil); err != nil {
		return fail(err)
	}
	s.putSubscription(created)
	return created.View(), nil
}

func (s *Service) UpdateSubscription(ctx context.Context, id string, patch SubscriptionPatch) (SubscriptionView, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	store, core, err := s.subscriptionBackend()
	if err != nil {
		return SubscriptionView{}, err
	}
	existing, err := store.GetSubscription(ctx, id)
	if err != nil {
		return SubscriptionView{}, err
	}
	updated := existing
	updated.Name = strings.TrimSpace(patch.Name)
	updated.AutoUpdate = patch.AutoUpdate
	updated.IntervalMinutes = patch.IntervalMinutes
	if patch.URL != nil {
		updated.URL = strings.TrimSpace(*patch.URL)
	}
	if err := ValidateSubscription(updated); err != nil {
		return SubscriptionView{}, err
	}
	updated, err = store.UpdateSubscription(ctx, updated)
	if err != nil {
		return SubscriptionView{}, err
	}
	fail := func(cause error) (SubscriptionView, error) {
		_, rollbackErr := store.UpdateSubscription(ctx, existing)
		if applyErr := applyDesired(ctx, store, core); applyErr != nil {
			rollbackErr = errors.Join(rollbackErr, applyErr)
		}
		combined := fmt.Errorf("%w; rollback: %v", cause, rollbackErr)
		return SubscriptionView{}, apperr.New(apperr.InvalidRequest, RedactError(combined, existing.URL, updated.URL))
	}
	if err := applyDesired(ctx, store, core); err != nil {
		return fail(err)
	}
	if updated.URL != existing.URL {
		provider, err := core.RefreshProvider(ctx, id)
		if err != nil {
			return fail(err)
		}
		if len(provider.Nodes) == 0 {
			return fail(errors.New("订阅无可用节点"))
		}
		updated = successfulSubscriptionUpdate(updated, provider)
		if err := store.SaveUpdateResult(ctx, id, updated.NodeCount, *updated.UpdatedOKAt, nil); err != nil {
			return fail(err)
		}
	}
	s.putSubscription(updated)
	return updated.View(), nil
}

func (s *Service) RefreshSubscription(ctx context.Context, id string) (SubscriptionView, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	store, core, err := s.subscriptionBackend()
	if err != nil {
		return SubscriptionView{}, err
	}
	subscription, err := store.GetSubscription(ctx, id)
	if err != nil {
		return SubscriptionView{}, err
	}
	provider, refreshErr := core.RefreshProvider(ctx, id)
	if refreshErr != nil {
		refreshErr = errors.New(RedactError(refreshErr, subscription.URL))
		if err := store.SaveUpdateResult(ctx, id, subscription.NodeCount, time.Time{}, refreshErr); err != nil {
			return SubscriptionView{}, err
		}
		now := time.Now().UTC()
		subscription.LastError = refreshErr.Error()
		subscription.LastErrorAt = &now
		s.putSubscription(subscription)
		return subscription.View(), apperr.New(apperr.UpstreamUnavailable, subscription.LastError)
	}
	if len(provider.Nodes) == 0 {
		refreshErr = errors.New("订阅无可用节点")
		if err := store.SaveUpdateResult(ctx, id, subscription.NodeCount, time.Time{}, refreshErr); err != nil {
			return SubscriptionView{}, err
		}
		now := time.Now().UTC()
		subscription.LastError = refreshErr.Error()
		subscription.LastErrorAt = &now
		s.putSubscription(subscription)
		return subscription.View(), apperr.New(apperr.InvalidRequest, subscription.LastError)
	}
	subscription = successfulSubscriptionUpdate(subscription, provider)
	if err := store.SaveUpdateResult(ctx, id, subscription.NodeCount, *subscription.UpdatedOKAt, nil); err != nil {
		return SubscriptionView{}, err
	}
	s.putSubscription(subscription)
	return subscription.View(), nil
}

func (s *Service) DeleteSubscription(ctx context.Context, id string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	store, core, err := s.subscriptionBackend()
	if err != nil {
		return err
	}
	existing, err := store.GetSubscription(ctx, id)
	if err != nil {
		return err
	}
	refs, err := store.SubscriptionRefs(ctx, id)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return apperr.WithRefs(apperr.New(apperr.InUse,
			"proxy subscription is in use: "+strings.Join(refs, ", ")), refs)
	}
	if err := store.DeleteSubscription(ctx, id); err != nil {
		return err
	}
	if err := applyDesired(ctx, store, core); err != nil {
		_, rollbackErr := store.CreateSubscription(ctx, existing)
		if applyErr := applyDesired(ctx, store, core); applyErr != nil {
			rollbackErr = errors.Join(rollbackErr, applyErr)
		}
		return apperr.New(apperr.EgressUnavailable, RedactError(fmt.Errorf("%w; rollback: %v", err, rollbackErr), existing.URL))
	}
	s.mu.Lock()
	delete(s.subs, id)
	s.mu.Unlock()
	return nil
}

func (s *Service) CreateFromNode(ctx context.Context, profile Profile) (ProfileView, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	store, core, err := s.subscriptionBackend()
	if err != nil {
		return ProfileView{}, err
	}
	profile.Kind = KindSubscription
	profile.Name = strings.TrimSpace(profile.Name)
	if err := validateName(profile.Name); err != nil {
		return ProfileView{}, err
	}
	provider, err := core.Provider(ctx, profile.SubscriptionID)
	if err != nil {
		return ProfileView{}, err
	}
	if !providerHasNode(provider, profile.NodeName) {
		return ProfileView{}, apperr.New(apperr.InvalidRequest, "node_name: 节点不存在或已失效")
	}
	minPort, maxPort := core.PortRange()
	created, err := store.CreateSubscriptionProfile(ctx, profile, minPort, maxPort)
	if err != nil {
		return ProfileView{}, err
	}
	if err := applyDesired(ctx, store, core); err != nil {
		rollbackErr := store.DeleteProfile(ctx, created.ID)
		if applyErr := applyDesired(ctx, store, core); applyErr != nil {
			rollbackErr = errors.Join(rollbackErr, applyErr)
		}
		return ProfileView{}, apperr.New(apperr.EgressUnavailable, RedactError(fmt.Errorf("%w; rollback: %v", err, rollbackErr)))
	}
	s.putProfile(created)
	return s.viewOf(created, 0), nil
}

func (s *Service) UpdateNodeProfile(ctx context.Context, id string, patch NodeProfilePatch) (ProfileView, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	store, core, err := s.subscriptionBackend()
	if err != nil {
		return ProfileView{}, err
	}
	existing, ok := s.Profile(id)
	if !ok {
		return ProfileView{}, apperr.New(apperr.NotFound, fmt.Sprintf("proxy profile %q not found", id))
	}
	if existing.Kind != KindSubscription {
		return ProfileView{}, apperr.New(apperr.InvalidRequest, "kind: 当前代理不是订阅代理")
	}
	if patch.SubscriptionID != "" && patch.SubscriptionID != existing.SubscriptionID {
		return ProfileView{}, apperr.New(apperr.InvalidRequest, "subscription_id: 所属订阅不可修改")
	}
	provider, err := core.Provider(ctx, existing.SubscriptionID)
	if err != nil {
		return ProfileView{}, err
	}
	if !providerHasNode(provider, patch.NodeName) {
		return ProfileView{}, apperr.New(apperr.InvalidRequest, "node_name: 节点不存在或已失效")
	}
	updated := existing
	updated.Name = strings.TrimSpace(patch.Name)
	updated.NodeName = patch.NodeName
	if err := validateName(updated.Name); err != nil {
		return ProfileView{}, err
	}
	updated, err = store.UpdateProfile(ctx, updated)
	if err != nil {
		return ProfileView{}, err
	}
	if err := applyDesired(ctx, store, core); err != nil {
		_, rollbackErr := store.UpdateProfile(ctx, existing)
		if applyErr := applyDesired(ctx, store, core); applyErr != nil {
			rollbackErr = errors.Join(rollbackErr, applyErr)
		}
		return ProfileView{}, apperr.New(apperr.EgressUnavailable, RedactError(fmt.Errorf("%w; rollback: %v", err, rollbackErr)))
	}
	s.putProfile(updated)
	s.pool.Invalidate(id)
	return s.viewOf(updated, 0), nil
}

func (s *Service) deleteSubscriptionProfile(ctx context.Context, profile Profile) error {
	store, core, err := s.subscriptionBackend()
	if err != nil {
		return err
	}
	refs, err := store.ProfileRefs(ctx, profile.ID)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return apperr.WithRefs(apperr.New(apperr.InUse,
			"proxy profile is in use: "+strings.Join(refs, ", ")), refs)
	}
	if err := store.DeleteProfile(ctx, profile.ID); err != nil {
		return err
	}
	if err := applyDesired(ctx, store, core); err != nil {
		_, rollbackErr := store.CreateProfile(ctx, profile)
		if applyErr := applyDesired(ctx, store, core); applyErr != nil {
			rollbackErr = errors.Join(rollbackErr, applyErr)
		}
		return apperr.New(apperr.EgressUnavailable, RedactError(fmt.Errorf("%w; rollback: %v", err, rollbackErr)))
	}
	s.mu.Lock()
	delete(s.byID, profile.ID)
	s.mu.Unlock()
	s.pool.Invalidate(profile.ID)
	return nil
}

func (s *Service) Nodes(ctx context.Context, subscriptionID, query, nodeType string) ([]NodeView, error) {
	_, core, err := s.subscriptionBackend()
	if err != nil {
		return nil, err
	}
	provider, err := core.Provider(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(strings.TrimSpace(query))
	nodeType = strings.ToLower(strings.TrimSpace(nodeType))
	s.mu.RLock()
	profiles := make([]Profile, 0, len(s.byID))
	for _, profile := range s.byID {
		profiles = append(profiles, profile)
	}
	s.mu.RUnlock()
	views := make([]NodeView, 0, len(provider.Nodes))
	for _, node := range provider.Nodes {
		if query != "" && !strings.Contains(strings.ToLower(node.Name), query) {
			continue
		}
		if nodeType != "" && strings.ToLower(node.Type) != nodeType {
			continue
		}
		view := NodeView{Name: node.Name, Type: node.Type, LatencyMS: cloneInt(node.LatencyMS), Timeout: node.Timeout}
		for _, profile := range profiles {
			if profile.Kind == KindSubscription && profile.SubscriptionID == subscriptionID && profile.NodeName == node.Name {
				view.Added = true
				view.ProfileID = profile.ID
				break
			}
		}
		views = append(views, view)
	}
	return views, nil
}

func (s *Service) Delay(ctx context.Context, subscriptionID string, names []string) (map[string]DelayResult, error) {
	_, core, err := s.subscriptionBackend()
	if err != nil {
		return nil, err
	}
	provider, err := core.Provider(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]struct{}, len(provider.Nodes))
	for _, node := range provider.Nodes {
		allowed[node.Name] = struct{}{}
	}
	results := make(map[string]DelayResult, len(names))
	seen := make(map[string]struct{}, len(names))
	sem := make(chan struct{}, 8)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range names {
		if _, duplicate := seen[name]; duplicate {
			continue
		}
		seen[name] = struct{}{}
		if _, ok := allowed[name]; !ok {
			mu.Lock()
			results[name] = DelayResult{Timeout: true, Error: "节点不存在或已失效"}
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			latency, delayErr := core.Delay(ctx, subscriptionID, name, s.testURL, 5*time.Second)
			result := DelayResult{}
			if delayErr != nil {
				result.Timeout = true
				result.Error = RedactError(delayErr)
			} else {
				result.LatencyMS = &latency
			}
			mu.Lock()
			results[name] = result
			mu.Unlock()
		}()
	}
	wg.Wait()
	return results, nil
}

func (s *Service) RestoreSubscriptions(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	store, core, err := s.subscriptionBackend()
	if err != nil {
		return err
	}
	d, err := desired(ctx, store)
	if err != nil {
		return err
	}
	if len(d.Subscriptions) == 0 {
		return nil
	}
	if err := core.Apply(ctx, d); err != nil {
		return apperr.New(apperr.EgressUnavailable, RedactError(err))
	}
	s.syncSubscriptionProviders(ctx)
	return nil
}

func (s *Service) RunSubscriptionSync(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.syncSubscriptionProviders(ctx)
		case <-ctx.Done():
			return
		}
	}
}

func (s *Service) syncSubscriptionProviders(ctx context.Context) {
	store, core, err := s.subscriptionBackend()
	if err != nil {
		return
	}
	subscriptions, err := store.ListSubscriptions(ctx)
	if err != nil {
		return
	}
	for _, subscription := range subscriptions {
		provider, providerErr := core.Provider(ctx, subscription.ID)
		if providerErr != nil {
			providerErr = errors.New(RedactError(providerErr, subscription.URL))
			if err := store.SaveUpdateResult(ctx, subscription.ID, subscription.NodeCount, time.Time{}, providerErr); err == nil {
				now := time.Now().UTC()
				subscription.LastError = providerErr.Error()
				subscription.LastErrorAt = &now
				s.putSubscription(subscription)
			}
			continue
		}
		if len(provider.Nodes) == 0 {
			providerErr = errors.New("订阅无可用节点")
			_ = store.SaveUpdateResult(ctx, subscription.ID, subscription.NodeCount, time.Time{}, providerErr)
			continue
		}
		subscription = successfulSubscriptionUpdate(subscription, provider)
		if err := store.SaveUpdateResult(ctx, subscription.ID, subscription.NodeCount, *subscription.UpdatedOKAt, nil); err == nil {
			s.putSubscription(subscription)
		}
	}
}

func successfulSubscriptionUpdate(subscription Subscription, provider ProviderInfo) Subscription {
	updatedAt := provider.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	subscription.NodeCount = len(provider.Nodes)
	subscription.UpdatedOKAt = &updatedAt
	subscription.LastError = ""
	subscription.LastErrorAt = nil
	return subscription
}

func providerHasNode(provider ProviderInfo, name string) bool {
	for _, node := range provider.Nodes {
		if node.Name == name {
			return true
		}
	}
	return false
}

func (s *Service) putSubscription(subscription Subscription) {
	s.mu.Lock()
	s.subs[subscription.ID] = subscription
	for id, profile := range s.byID {
		if profile.SubscriptionID == subscription.ID {
			profile.SubscriptionName = subscription.Name
			s.byID[id] = profile
		}
	}
	s.mu.Unlock()
}

func cloneInt(value *int) *int {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func (c *Core) PortRange() (int, int) {
	return c.cfg.PortMin, c.cfg.PortMax
}

func (c *Core) RefreshProvider(ctx context.Context, subscriptionID string) (ProviderInfo, error) {
	if err := validRenderID(subscriptionID); err != nil {
		return ProviderInfo{}, apperr.New(apperr.InvalidRequest, "subscription_id: 无效")
	}
	ctl, err := c.readyController()
	if err != nil {
		return ProviderInfo{}, err
	}
	providerPath := filepath.Join(c.cfg.Dir, "providers", subscriptionID+".yaml")
	backup, readErr := os.ReadFile(providerPath)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return ProviderInfo{}, fmt.Errorf("egress: backup provider cache: %w", readErr)
	}
	updateErr := ctl.UpdateProvider(ctx, subscriptionID)
	if updateErr == nil {
		updateErr = c.RefreshNodes(ctx)
	}
	var provider ProviderInfo
	if updateErr == nil {
		provider, updateErr = ctl.Provider(ctx, subscriptionID)
	}
	if updateErr == nil && len(provider.Nodes) == 0 {
		updateErr = errors.New("订阅无可用节点")
	}
	if updateErr == nil {
		return provider, nil
	}
	if backup != nil {
		restoreErr := os.WriteFile(providerPath, backup, 0o600)
		if restoreErr == nil {
			restoreErr = os.Chmod(providerPath, 0o600)
		}
		if restoreErr == nil {
			restoreErr = ctl.Reload(ctx, filepath.Join(c.cfg.Dir, "active.yaml"))
		}
		if restoreErr == nil {
			restoreErr = c.RefreshNodes(ctx)
		}
		if restoreErr != nil {
			updateErr = fmt.Errorf("%w; restore provider cache: %v", updateErr, restoreErr)
		}
	}
	return ProviderInfo{}, updateErr
}
