package proxyprovider

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"flowpilot/internal/database"
	"flowpilot/internal/models"
	"flowpilot/internal/proxy"
	"flowpilot/internal/validation"

	"github.com/google/uuid"
)

// Service manages syncing configured proxy providers into the proxy pool on demand and on schedule.
type Service struct {
	db      *database.DB
	manager *proxy.Manager

	stopOnce sync.Once
	stopCh   chan struct{}
}

func NewService(db *database.DB, manager *proxy.Manager) *Service {
	return &Service{
		db:      db,
		manager: manager,
		stopCh:  make(chan struct{}),
	}
}

func (s *Service) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
}

// StartAutoSync periodically syncs enabled providers whose AutoSyncMinutes interval has elapsed.
func (s *Service) StartAutoSync(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			s.syncDueProviders(ctx)
		case <-s.stopCh:
			return
		case <-ctx.Done():
			return
		}
	}
}

func (s *Service) syncDueProviders(ctx context.Context) {
	providers, err := s.db.ListProxyProviders(ctx)
	if err != nil {
		log.Printf("proxyprovider auto-sync: list providers: %v", err)
		return
	}
	now := time.Now()
	sem := make(chan struct{}, 5)
	var wg sync.WaitGroup
	for _, p := range providers {
		if !p.Enabled || p.AutoSyncMinutes <= 0 {
			continue
		}
		if p.LastSyncAt != nil && now.Sub(*p.LastSyncAt) < time.Duration(p.AutoSyncMinutes)*time.Minute {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			syncCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			if _, syncErr := s.SyncProvider(syncCtx, id, false); syncErr != nil {
				log.Printf("proxyprovider auto-sync %s failed: %v", id, syncErr)
			}
		}(p.ID)
	}
	wg.Wait()
}

// ResolveProxies builds or fetches normalized proxies from a provider configuration without mutating DB.
func ResolveProxies(ctx context.Context, cfg models.ProxyProviderConfig) ([]ParsedProxy, int, error) {
	preset := LookupPreset(cfg.PresetID)
	mode := SetupMode(strings.TrimSpace(cfg.SetupMode))
	if mode == "" && preset != nil {
		mode = preset.SetupMode
	}

	// If user supplied a custom API URL in api_or_manual mode, fetch via API.
	if mode == SetupAPISync || (mode == SetupAPIOrManual && strings.TrimSpace(cfg.APIURL) != "") {
		return FetchProviderProxies(ctx, cfg, preset)
	}

	// Otherwise build rotating or sticky-session gateway endpoints.
	if mode == SetupGateway || strings.TrimSpace(cfg.GatewayHost) != "" || (preset != nil && preset.GatewayHost != "") {
		items, err := BuildGatewayProxies(cfg, preset)
		return items, 0, err
	}

	return nil, 0, fmt.Errorf("provide an API URL or gateway host:port to configure %s", firstNonEmpty(cfg.Name, cfg.PresetID))
}

// TestProvider validates connectivity before or after saving a provider configuration.
func (s *Service) TestProvider(ctx context.Context, cfg models.ProxyProviderConfig, checkURL string) models.ProviderTestResult {
	start := time.Now()
	items, _, err := ResolveProxies(ctx, cfg)
	if err != nil {
		return models.ProviderTestResult{OK: false, Error: err.Error()}
	}
	if len(items) == 0 {
		return models.ProviderTestResult{OK: false, Error: "provider returned 0 usable proxies"}
	}

	sample := items[0]
	probeTarget := checkURL
	if probeTarget == "" {
		probeTarget = "https://api.ipify.org?format=json"
	}
	outcome := proxy.ProbeProxy(ctx, models.Proxy{
		Server:   sample.Server,
		Protocol: sample.Protocol,
		Username: sample.Username,
		Password: sample.Password,
	}, probeTarget, 10*time.Second)

	elapsed := time.Since(start).Milliseconds()
	if !outcome.Healthy {
		msg := ""
		if outcome.Err != nil {
			msg = outcome.Err.Error()
		}
		return models.ProviderTestResult{
			OK:          false,
			LatencyMs:   elapsed,
			SampleProxy: sample.Server,
			ProxyCount:  len(items),
			Error:       fmt.Sprintf("fetched %d proxies, sample probe failed: %s", len(items), msg),
		}
	}

	return models.ProviderTestResult{
		OK:          true,
		LatencyMs:   int64(outcome.Latency),
		ExitIP:      outcome.ExitIP,
		Country:     sample.Geo,
		SampleProxy: sample.Server,
		ProxyCount:  len(items),
		Message:     fmt.Sprintf("Verified %d proxy endpoint(s) · sample %dms", len(items), outcome.Latency),
	}
}

// SyncProvider fetches/generates proxies for a saved provider and atomically updates the pool.
func (s *Service) SyncProvider(ctx context.Context, providerID string, runHealthCheck bool) (models.ProviderSyncResult, error) {
	start := time.Now()
	cfg, err := s.db.GetProxyProvider(ctx, providerID)
	if err != nil {
		return models.ProviderSyncResult{ProviderID: providerID, Error: err.Error()}, err
	}
	preset := LookupPreset(cfg.PresetID)
	res := models.ProviderSyncResult{
		ProviderID:   cfg.ID,
		ProviderName: cfg.Name,
		SyncedAt:     time.Now(),
	}

	items, skipped, err := ResolveProxies(ctx, *cfg)
	if err != nil {
		_ = s.db.UpdateProxyProviderSyncStatus(context.WithoutCancel(ctx), cfg.ID, 0, err.Error())
		res.Error = err.Error()
		res.DurationMs = time.Since(start).Milliseconds()
		return res, err
	}
	res.Fetched = len(items)
	res.Skipped = skipped

	proxyType := NormalizeProxyType(*cfg, preset)
	now := time.Now()
	dbProxies := make([]models.Proxy, 0, len(items))
	seen := make(map[string]struct{}, len(items))

	for _, item := range items {
		proto := item.Protocol
		if proto == "" {
			proto = models.ProxyHTTP
		}
		if validation.ValidateProxy(item.Server, proto) != nil {
			res.Skipped++
			continue
		}
		dedupeKey := item.Server + "|" + string(proto) + "|" + item.Geo + "|" + item.Username
		if _, dup := seen[dedupeKey]; dup {
			res.Skipped++
			continue
		}
		seen[dedupeKey] = struct{}{}

		status := models.ProxyStatusUnknown
		// Gateway entries don't require pre-probing to be usable when explicitly configured.
		if SetupMode(cfg.SetupMode) == SetupGateway {
			status = models.ProxyStatusHealthy
		}
		dbProxies = append(dbProxies, models.Proxy{
			ID:           uuid.New().String(),
			Server:       item.Server,
			Protocol:     proto,
			Username:     item.Username,
			Password:     item.Password,
			Geo:          strings.ToUpper(strings.TrimSpace(item.Geo)),
			City:         strings.TrimSpace(item.City),
			ProxyType:    firstNonEmpty(item.ProxyType, proxyType),
			ProviderID:   cfg.ID,
			ProviderName: cfg.Name,
			Status:       status,
			Latency:      item.Latency,
			CreatedAt:    now,
		})
	}

	added, updated, err := s.db.ReplaceProviderProxies(ctx, cfg.ID, dbProxies)
	if err != nil {
		_ = s.db.UpdateProxyProviderSyncStatus(context.WithoutCancel(ctx), cfg.ID, 0, err.Error())
		res.Error = err.Error()
		res.DurationMs = time.Since(start).Milliseconds()
		return res, err
	}
	res.Added = added
	res.Updated = updated

	_ = s.db.UpdateProxyProviderSyncStatus(context.WithoutCancel(ctx), cfg.ID, len(dbProxies), "")
	if s.manager != nil {
		s.manager.InvalidateCache()
		if runHealthCheck && len(dbProxies) > 0 && len(dbProxies) <= 250 {
			hcCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
			_ = s.manager.CheckProxiesByProvider(hcCtx, cfg.ID)
			cancel()
		}
	}
	res.DurationMs = time.Since(start).Milliseconds()
	return res, nil
}
