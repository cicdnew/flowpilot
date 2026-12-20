package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"flowpilot/internal/database"
	"flowpilot/internal/models"

	xproxy "golang.org/x/net/proxy"
)

const (
	defaultHealthCheckURL         = "http://chhotu-bin.infy.uk"
	defaultHealthCheckInterval    = 300
	defaultHealthCheckConcurrency = 50
	defaultMaxFailures            = 3
	healthCheckTimeout            = 10 * time.Second
)

// Manager handles proxy pool selection, rotation, cooldowns, and health checks.
var ErrNoHealthyProxies = errors.New("no healthy proxies available")
var ErrProxyRateLimited = errors.New("all matching proxies are currently rate limited")
var ErrProxyInUse = errors.New("all matching proxies are currently exclusively leased by active browser processes")

// CheckOutcome captures the result of testing a single proxy endpoint.
type CheckOutcome struct {
	Healthy bool
	Latency int
	ExitIP  string
	Err     error
}

type poolSnapshot struct {
	version uint64
	healthy []models.Proxy
	byGeo   map[string][]models.Proxy
}

type Reservation struct {
	manager *Manager
	proxy   models.Proxy
	once    sync.Once
}

func (r *Reservation) Proxy() models.Proxy {
	return r.proxy
}

func (r *Reservation) ProxyID() string {
	return r.proxy.ID
}

func (r *Reservation) ProxyConfig() models.ProxyConfig {
	return r.proxy.ToProxyConfig()
}

func (r *Reservation) Complete(success bool) error {
	var err error
	r.once.Do(func() {
		err = r.manager.completeReservation(r.proxy.ID, success)
	})
	return err
}

func (r *Reservation) Release() error {
	return r.Complete(false)
}

// Manager handles proxy pool selection, rotation, circuit-breaker cooldowns, and health checks.
type Manager struct {
	db     *database.DB
	config models.ProxyPoolConfig

	cacheMu  sync.RWMutex
	snapshot *poolSnapshot

	mu                   sync.Mutex
	rrIndex              int
	activeReservations   map[string]int
	countryFallbackCount map[string]int
	requestTimes         map[string][]time.Time
	consecutiveFailures  map[string]int
	cooldownUntil        map[string]time.Time
	now                  func() time.Time
	stopOnce             sync.Once
	stopCh               chan struct{}
}

// NewManager creates a new proxy manager.
func NewManager(db *database.DB, config models.ProxyPoolConfig) *Manager {
	if config.HealthCheckURL == "" {
		config.HealthCheckURL = defaultHealthCheckURL
	}
	if config.HealthCheckInterval == 0 {
		config.HealthCheckInterval = defaultHealthCheckInterval
	}
	if config.HealthCheckConcurrency <= 0 {
		config.HealthCheckConcurrency = defaultHealthCheckConcurrency
	}
	if config.MaxFailures == 0 {
		config.MaxFailures = defaultMaxFailures
	}

	return &Manager{
		db:                   db,
		config:               config,
		activeReservations:   make(map[string]int),
		countryFallbackCount: make(map[string]int),
		requestTimes:         make(map[string][]time.Time),
		consecutiveFailures:  make(map[string]int),
		cooldownUntil:        make(map[string]time.Time),
		now:                  time.Now,
		stopCh:               make(chan struct{}),
	}
}

func (m *Manager) InvalidateCache() {
	m.cacheMu.Lock()
	m.snapshot = nil
	m.cacheMu.Unlock()
}

func (m *Manager) getHealthySnapshot(ctx context.Context) (*poolSnapshot, error) {
	currentVersion := m.db.ProxyVersion()

	m.cacheMu.RLock()
	snap := m.snapshot
	m.cacheMu.RUnlock()
	if snap != nil && snap.version == currentVersion {
		return snap, nil
	}

	proxies, err := m.db.ListHealthyProxies(ctx)
	if err != nil {
		return nil, fmt.Errorf("list healthy proxies: %w", err)
	}
	// Re-read version after query so concurrent writes invalidate properly on the next call.
	byGeo := make(map[string][]models.Proxy)
	for _, p := range proxies {
		key := strings.ToUpper(strings.TrimSpace(p.Geo))
		if key != "" {
			byGeo[key] = append(byGeo[key], p)
		}
	}
	next := &poolSnapshot{
		version: currentVersion,
		healthy: proxies,
		byGeo:   byGeo,
	}
	m.cacheMu.Lock()
	if m.db.ProxyVersion() == currentVersion {
		m.snapshot = next
	}
	m.cacheMu.Unlock()
	return next, nil
}

func (m *Manager) dbWriteContext(parent context.Context) (context.Context, context.CancelFunc) {
	const dbWriteTimeout = 5 * time.Second
	return context.WithTimeout(parent, dbWriteTimeout)
}

func logUpdateProxyHealthError(proxyID string, err error) {
	log.Printf("update proxy %s health: %v", proxyID, err)
}

// StartHealthChecks begins periodic proxy health checks.
func (m *Manager) StartHealthChecks(ctx context.Context) {
	m.mu.Lock()
	interval := m.config.HealthCheckInterval
	m.mu.Unlock()
	if interval <= 0 {
		interval = defaultHealthCheckInterval
	}
	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()

	m.checkAll(ctx)

	for {
		select {
		case <-ticker.C:
			m.checkAll(ctx)
			m.mu.Lock()
			nextInterval := m.config.HealthCheckInterval
			m.mu.Unlock()
			if nextInterval > 0 && nextInterval != interval {
				interval = nextInterval
				ticker.Reset(time.Duration(interval) * time.Second)
			}
		case <-m.stopCh:
			return
		case <-ctx.Done():
			return
		}
	}
}

// Stop halts the health check loop. Safe to call multiple times.
func (m *Manager) Stop() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
}

// UpdateHealthCheckConfig updates the health check interval (in seconds) and URL.
func (m *Manager) UpdateHealthCheckConfig(intervalSeconds int, rawURL string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if intervalSeconds > 0 {
		m.config.HealthCheckInterval = intervalSeconds
	}
	if rawURL != "" {
		m.config.HealthCheckURL = rawURL
	}
}

func (m *Manager) SetConfig(cfg models.ProxyPoolConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cfg.Strategy != "" {
		m.config.Strategy = cfg.Strategy
	}
	if cfg.HealthCheckInterval > 0 {
		m.config.HealthCheckInterval = cfg.HealthCheckInterval
	}
	if cfg.HealthCheckConcurrency > 0 {
		m.config.HealthCheckConcurrency = cfg.HealthCheckConcurrency
	}
	if cfg.MaxFailures > 0 {
		m.config.MaxFailures = cfg.MaxFailures
	}
	if cfg.CooldownSeconds >= 0 {
		m.config.CooldownSeconds = cfg.CooldownSeconds
	}
	if cfg.HealthCheckURL != "" {
		m.config.HealthCheckURL = cfg.HealthCheckURL
	}
}

func (m *Manager) GetConfig() models.ProxyPoolConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.config
}

func (m *Manager) healthCheckURL() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.config.HealthCheckURL
}

func (m *Manager) healthCheckConcurrency() int {
	m.mu.Lock()
	c := m.config.HealthCheckConcurrency
	m.mu.Unlock()
	if c <= 0 {
		return defaultHealthCheckConcurrency
	}
	if c > 200 {
		return 200
	}
	return c
}

func (m *Manager) ActiveReservationCounts() map[string]int {
	m.mu.Lock()
	defer m.mu.Unlock()
	counts := make(map[string]int, len(m.activeReservations))
	for id, count := range m.activeReservations {
		if count > 0 {
			counts[id] = count
		}
	}
	return counts
}

func (m *Manager) CheckAllProxies(ctx context.Context) error {
	proxies, err := m.db.ListProxies(ctx)
	if err != nil {
		return fmt.Errorf("list proxies for health check: %w", err)
	}
	m.checkProxyBatch(ctx, proxies)
	return nil
}

func (m *Manager) CheckProxiesByProvider(ctx context.Context, providerID string) error {
	proxies, err := m.db.ListProxies(ctx)
	if err != nil {
		return fmt.Errorf("list proxies for provider health check: %w", err)
	}
	subset := make([]models.Proxy, 0)
	for _, p := range proxies {
		if p.ProviderID == providerID {
			subset = append(subset, p)
		}
	}
	m.checkProxyBatch(ctx, subset)
	return nil
}

func (m *Manager) CheckProxyByID(ctx context.Context, proxyID string) error {
	proxies, err := m.db.ListProxies(ctx)
	if err != nil {
		return fmt.Errorf("list proxies for health check: %w", err)
	}
	for _, p := range proxies {
		if p.ID == proxyID {
			m.checkProxy(ctx, p)
			return nil
		}
	}
	return fmt.Errorf("proxy %s not found", proxyID)
}

// SelectProxy picks a proxy based on the configured rotation strategy.
func (m *Manager) SelectProxy(ctx context.Context, geo string) (*models.Proxy, error) {
	selected, _, direct, err := m.SelectProxyWithFallback(ctx, geo, models.ProxyFallbackStrict)
	if direct || err != nil {
		return nil, err
	}
	return selected, nil
}

func (m *Manager) SelectProxyWithFallback(ctx context.Context, geo string, fallback models.ProxyRoutingFallback) (*models.Proxy, bool, bool, error) {
	filtered, fallbackUsed, direct, err := m.filterHealthyByGeo(ctx, geo, fallback)
	if err != nil || direct {
		return nil, fallbackUsed, direct, err
	}
	if fallbackUsed {
		m.recordFallback(geo)
	}

	var selected models.Proxy
	if strings.TrimSpace(geo) != "" {
		selected = m.selectRandom(filtered)
	} else {
		m.mu.Lock()
		strategy := m.config.Strategy
		m.mu.Unlock()
		switch strategy {
		case models.RotationRoundRobin:
			selected = m.selectRoundRobin(filtered)
		case models.RotationRandom:
			selected = m.selectRandom(filtered)
		case models.RotationLeastUsed:
			selected = m.selectLeastUsed(filtered)
		case models.RotationLowestLatency:
			selected = m.selectLowestLatency(filtered)
		case models.RotationWeightedBest:
			selected = m.selectWeightedBest(filtered)
		default:
			selected = m.selectRoundRobin(filtered)
		}
	}
	return &selected, fallbackUsed, false, nil
}

// RecordUsage records whether a proxy was used successfully and manages circuit-breaker cooldowns.
func (m *Manager) RecordUsage(proxyID string, success bool) error {
	m.mu.Lock()
	maxFailures := m.config.MaxFailures
	cooldownSecs := m.config.CooldownSeconds
	if success {
		delete(m.consecutiveFailures, proxyID)
		delete(m.cooldownUntil, proxyID)
	} else if cooldownSecs > 0 {
		m.consecutiveFailures[proxyID]++
		if maxFailures <= 0 {
			maxFailures = defaultMaxFailures
		}
		if m.consecutiveFailures[proxyID] >= maxFailures {
			m.cooldownUntil[proxyID] = m.now().Add(time.Duration(cooldownSecs) * time.Second)
		}
	}
	m.mu.Unlock()

	dbCtx, cancel := m.dbWriteContext(context.TODO())
	defer cancel()
	return m.db.IncrementProxyUsage(dbCtx, proxyID, success)
}

func (m *Manager) ReserveProxy(ctx context.Context, geo string) (*Reservation, error) {
	lease, _, direct, err := m.ReserveProxyWithFallback(ctx, geo, models.ProxyFallbackStrict)
	if direct || err != nil {
		return nil, err
	}
	return lease, nil
}

func (m *Manager) ReserveProxyWithFallback(ctx context.Context, geo string, fallback models.ProxyRoutingFallback) (*Reservation, bool, bool, error) {
	return m.reserveProxyWithOptions(ctx, geo, fallback, false)
}

func (m *Manager) ReserveUniqueProxyWithFallback(ctx context.Context, geo string, fallback models.ProxyRoutingFallback) (*Reservation, bool, bool, error) {
	return m.reserveProxyWithOptions(ctx, geo, fallback, true)
}

func (m *Manager) reserveProxyWithOptions(ctx context.Context, geo string, fallback models.ProxyRoutingFallback, exclusive bool) (*Reservation, bool, bool, error) {
	filtered, fallbackUsed, direct, err := m.filterHealthyByGeo(ctx, geo, fallback)
	if err != nil || direct {
		return nil, fallbackUsed, direct, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	eligible := m.filterCooldownAvailableLocked(filtered, now)
	if len(eligible) == 0 {
		// Fall back to full healthy pool if every matching proxy is only in soft cooldown.
		eligible = filtered
	}

	rateAvailable, wait := m.filterRateAvailableLocked(eligible, now)
	if len(rateAvailable) == 0 {
		return nil, fallbackUsed, false, fmt.Errorf("%w (geo=%s, retry_after=%s)", ErrProxyRateLimited, geo, wait)
	}

	candidates, err := m.selectCandidatesLocked(rateAvailable, geo, exclusive)
	if err != nil {
		return nil, fallbackUsed, false, err
	}

	selected := m.pickCandidateLocked(candidates, strings.TrimSpace(geo) != "")
	m.activeReservations[selected.ID]++
	m.recordSelectionLocked(selected)
	if fallbackUsed {
		m.countryFallbackCount[normalizeCountry(geo)]++
	}

	return &Reservation{manager: m, proxy: selected}, fallbackUsed, false, nil
}

func (m *Manager) filterCooldownAvailableLocked(proxies []models.Proxy, now time.Time) []models.Proxy {
	if len(m.cooldownUntil) == 0 {
		return proxies
	}
	out := make([]models.Proxy, 0, len(proxies))
	for _, p := range proxies {
		until, cooling := m.cooldownUntil[p.ID]
		if !cooling || !now.Before(until) {
			if cooling {
				delete(m.cooldownUntil, p.ID)
			}
			out = append(out, p)
		}
	}
	return out
}

func (m *Manager) selectCandidatesLocked(proxies []models.Proxy, geo string, exclusive bool) ([]models.Proxy, error) {
	if exclusive {
		unreserved := make([]models.Proxy, 0, len(proxies))
		for _, p := range proxies {
			if m.activeReservations[p.ID] == 0 {
				unreserved = append(unreserved, p)
			}
		}
		if len(unreserved) == 0 {
			return nil, fmt.Errorf("%w (geo=%s)", ErrProxyInUse, geo)
		}
		return unreserved, nil
	}
	minReserved := math.MaxInt
	candidates := make([]models.Proxy, 0, len(proxies))
	for _, p := range proxies {
		reserved := m.activeReservations[p.ID]
		if reserved < minReserved {
			minReserved = reserved
			candidates = candidates[:0]
			candidates = append(candidates, p)
		} else if reserved == minReserved {
			candidates = append(candidates, p)
		}
	}
	return candidates, nil
}

func (m *Manager) pickCandidateLocked(candidates []models.Proxy, randomWithinPool bool) models.Proxy {
	if randomWithinPool {
		return m.selectRandom(candidates)
	}
	switch m.config.Strategy {
	case models.RotationRoundRobin:
		idx := m.rrIndex % len(candidates)
		m.rrIndex++
		return candidates[idx]
	case models.RotationRandom:
		return m.selectRandom(candidates)
	case models.RotationLeastUsed:
		return m.selectLeastUsed(candidates)
	case models.RotationLowestLatency:
		return m.selectLowestLatency(candidates)
	case models.RotationWeightedBest:
		return m.selectWeightedBest(candidates)
	default:
		idx := m.rrIndex % len(candidates)
		m.rrIndex++
		return candidates[idx]
	}
}

func (m *Manager) HasAvailableProxy(ctx context.Context, geo string, fallback models.ProxyRoutingFallback) (bool, time.Duration, error) {
	return m.HasAvailableProxyWithOptions(ctx, geo, fallback, false)
}

func (m *Manager) HasAvailableProxyWithOptions(ctx context.Context, geo string, fallback models.ProxyRoutingFallback, exclusive bool) (bool, time.Duration, error) {
	filtered, _, direct, err := m.filterHealthyByGeo(ctx, geo, fallback)
	if direct {
		return true, 0, nil
	}
	if err != nil {
		return false, 0, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rateAvailable, wait := m.filterRateAvailableLocked(filtered, m.now())
	if len(rateAvailable) == 0 {
		return false, wait, nil
	}
	if exclusive {
		for _, p := range rateAvailable {
			if m.activeReservations[p.ID] == 0 {
				return true, 0, nil
			}
		}
		return false, 150 * time.Millisecond, nil
	}
	return true, 0, nil
}

func (m *Manager) filterHealthyByGeo(ctx context.Context, geo string, fallback models.ProxyRoutingFallback) ([]models.Proxy, bool, bool, error) {
	snap, err := m.getHealthySnapshot(ctx)
	if err != nil {
		return nil, false, false, err
	}

	geoKey := strings.ToUpper(strings.TrimSpace(geo))
	var filtered []models.Proxy
	if geoKey == "" {
		filtered = snap.healthy
	} else {
		filtered = snap.byGeo[geoKey]
	}

	fallbackUsed := false
	if len(filtered) == 0 {
		switch fallback {
		case models.ProxyFallbackAny:
			filtered = snap.healthy
			fallbackUsed = geoKey != ""
		case models.ProxyFallbackDirect:
			return nil, true, true, nil
		default:
			return nil, false, false, fmt.Errorf("%w (geo=%s)", ErrNoHealthyProxies, geo)
		}
	}
	if len(filtered) == 0 {
		return nil, false, false, fmt.Errorf("%w (geo=%s)", ErrNoHealthyProxies, geo)
	}
	return filtered, fallbackUsed, false, nil
}

func (m *Manager) rateLimitStatus(proxies []models.Proxy) ([]models.Proxy, time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.filterRateAvailableLocked(proxies, m.now())
}

func (m *Manager) filterRateAvailableLocked(proxies []models.Proxy, now time.Time) ([]models.Proxy, time.Duration) {
	available := make([]models.Proxy, 0, len(proxies))
	var minWait time.Duration
	for _, p := range proxies {
		remaining, wait := m.rateLimitStatusLocked(p, now)
		if remaining > 0 {
			available = append(available, p)
			continue
		}
		if minWait == 0 || (wait > 0 && wait < minWait) {
			minWait = wait
		}
	}
	return available, minWait
}

func (m *Manager) rateLimitStatusLocked(proxy models.Proxy, now time.Time) (int, time.Duration) {
	if proxy.MaxRequestsPerMinute <= 0 {
		return math.MaxInt, 0
	}
	windowStart := now.Add(-time.Minute)
	times := m.requestTimes[proxy.ID]
	kept := times[:0]
	for _, ts := range times {
		if ts.After(windowStart) {
			kept = append(kept, ts)
		}
	}
	m.requestTimes[proxy.ID] = kept
	remaining := proxy.MaxRequestsPerMinute - len(kept)
	if remaining > 0 {
		return remaining, 0
	}
	wait := time.Minute - now.Sub(kept[0])
	if wait < 0 {
		wait = 0
	}
	return 0, wait
}

func (m *Manager) recordSelectionLocked(proxy models.Proxy) {
	if proxy.MaxRequestsPerMinute <= 0 {
		return
	}
	m.requestTimes[proxy.ID] = append(m.requestTimes[proxy.ID], m.now())
}

func (m *Manager) completeReservation(proxyID string, success bool) error {
	m.mu.Lock()
	if m.activeReservations[proxyID] > 1 {
		m.activeReservations[proxyID]--
	} else {
		delete(m.activeReservations, proxyID)
	}
	m.mu.Unlock()
	return m.RecordUsage(proxyID, success)
}

func (m *Manager) ActiveReservations(proxyID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeReservations[proxyID]
}

func (m *Manager) selectRoundRobin(proxies []models.Proxy) models.Proxy {
	m.mu.Lock()
	defer m.mu.Unlock()

	idx := m.rrIndex % len(proxies)
	m.rrIndex++
	return proxies[idx]
}

func filterProxiesByGeo(proxies []models.Proxy, geo string) []models.Proxy {
	geo = strings.TrimSpace(geo)
	if geo == "" {
		return proxies
	}
	filtered := make([]models.Proxy, 0, len(proxies))
	for _, p := range proxies {
		if strings.EqualFold(strings.TrimSpace(p.Geo), geo) {
			filtered = append(filtered, p)
		}
	}
	return filtered
}

func normalizeCountry(geo string) string {
	geo = strings.ToUpper(strings.TrimSpace(geo))
	if geo == "" {
		return "UNSPECIFIED"
	}
	return geo
}

func (m *Manager) recordFallback(geo string) {
	key := normalizeCountry(geo)
	m.mu.Lock()
	m.countryFallbackCount[key]++
	m.mu.Unlock()
}

func (m *Manager) CountryStats(proxies []models.Proxy, activeLocalEndpoints map[string]int) []models.ProxyCountryStats {
	m.mu.Lock()
	reservations := make(map[string]int, len(m.activeReservations))
	for id, count := range m.activeReservations {
		reservations[id] = count
	}
	fallbacks := make(map[string]int, len(m.countryFallbackCount))
	for country, count := range m.countryFallbackCount {
		fallbacks[country] = count
	}
	m.mu.Unlock()

	statsByCountry := make(map[string]*models.ProxyCountryStats)
	for _, p := range proxies {
		country := normalizeCountry(p.Geo)
		stat := statsByCountry[country]
		if stat == nil {
			stat = &models.ProxyCountryStats{Country: country}
			statsByCountry[country] = stat
		}
		stat.Total++
		if p.Status == models.ProxyStatusHealthy {
			stat.Healthy++
		}
		stat.TotalUsed += p.TotalUsed
		stat.ActiveReservations += reservations[p.ID]
		if activeLocalEndpoints != nil {
			stat.ActiveLocalEndpoints += activeLocalEndpoints[p.ID]
		}
	}
	for country, count := range fallbacks {
		stat := statsByCountry[country]
		if stat == nil {
			stat = &models.ProxyCountryStats{Country: country}
			statsByCountry[country] = stat
		}
		stat.FallbackAssignments = count
	}

	stats := make([]models.ProxyCountryStats, 0, len(statsByCountry))
	for _, stat := range statsByCountry {
		stats = append(stats, *stat)
	}
	return stats
}

func (m *Manager) selectRandom(proxies []models.Proxy) models.Proxy {
	idx := rand.Intn(len(proxies))
	return proxies[idx]
}

func (m *Manager) selectLeastUsed(proxies []models.Proxy) models.Proxy {
	best := proxies[0]
	for i := 1; i < len(proxies); i++ {
		if proxies[i].TotalUsed < best.TotalUsed {
			best = proxies[i]
		}
	}
	return best
}

func (m *Manager) selectLowestLatency(proxies []models.Proxy) models.Proxy {
	best := proxies[0]
	for i := 1; i < len(proxies); i++ {
		if proxies[i].Latency > 0 && (best.Latency == 0 || proxies[i].Latency < best.Latency) {
			best = proxies[i]
		}
	}
	return best
}

func (m *Manager) selectWeightedBest(proxies []models.Proxy) models.Proxy {
	best := proxies[0]
	bestScore := proxyScore(best)
	for i := 1; i < len(proxies); i++ {
		s := proxyScore(proxies[i])
		if s > bestScore {
			best = proxies[i]
			bestScore = s
		}
	}
	return best
}

func proxyScore(p models.Proxy) float64 {
	success := p.SuccessRate
	if p.TotalUsed == 0 {
		success = 0.85
	}
	latencyFactor := 1.0
	if p.Latency > 0 {
		latencyFactor = 1.0 / (1.0 + float64(p.Latency)/500.0)
	}
	return success*0.7 + latencyFactor*0.3
}

func (m *Manager) checkAll(ctx context.Context) {
	proxies, err := m.db.ListProxies(ctx)
	if err != nil {
		log.Printf("health check: list proxies: %v", err)
		return
	}
	m.checkProxyBatch(ctx, proxies)
}

func (m *Manager) checkProxyBatch(ctx context.Context, proxies []models.Proxy) {
	if len(proxies) == 0 {
		return
	}
	concurrency := m.healthCheckConcurrency()
	if concurrency > len(proxies) {
		concurrency = len(proxies)
	}

	updates := make([]database.ProxyHealthUpdate, len(proxies))
	var wg sync.WaitGroup
	sem := make(chan struct{}, concurrency)
	checkURL := m.healthCheckURL()

	for i, p := range proxies {
		wg.Add(1)
		go func(idx int, px models.Proxy) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			outcome := ProbeProxy(ctx, px, checkURL, healthCheckTimeout)
			status := models.ProxyStatusUnhealthy
			if outcome.Healthy {
				status = models.ProxyStatusHealthy
				m.mu.Lock()
				delete(m.consecutiveFailures, px.ID)
				delete(m.cooldownUntil, px.ID)
				m.mu.Unlock()
			}
			updates[idx] = database.ProxyHealthUpdate{
				ID:      px.ID,
				Status:  status,
				Latency: outcome.Latency,
				ExitIP:  outcome.ExitIP,
			}
		}(i, p)
	}
	wg.Wait()

	dbCtx := context.WithoutCancel(ctx)
	writeCtx, cancel := m.dbWriteContext(dbCtx)
	defer cancel()
	if err := m.db.UpdateProxyHealthBatch(writeCtx, updates); err != nil {
		log.Printf("batch update proxy health: %v", err)
	}
}

func (m *Manager) checkProxy(ctx context.Context, proxy models.Proxy) {
	outcome := ProbeProxy(ctx, proxy, m.healthCheckURL(), healthCheckTimeout)
	status := models.ProxyStatusUnhealthy
	if outcome.Healthy {
		status = models.ProxyStatusHealthy
	}
	dbCtx := context.WithoutCancel(ctx)
	writeCtx, cancel := m.dbWriteContext(dbCtx)
	dbErr := m.db.UpdateProxyHealthWithIP(writeCtx, proxy.ID, status, outcome.Latency, outcome.ExitIP)
	cancel()
	if dbErr != nil {
		logUpdateProxyHealthError(proxy.ID, dbErr)
	}
}

// ProbeProxy tests one proxy against checkURL and extracts an exit IP when present.
func ProbeProxy(ctx context.Context, proxy models.Proxy, checkURL string, timeout time.Duration) CheckOutcome {
	if timeout <= 0 {
		timeout = healthCheckTimeout
	}
	if checkURL == "" {
		checkURL = defaultHealthCheckURL
	}
	proto := proxy.Protocol
	if proto == "" {
		proto = models.ProxyHTTP
	}

	transport, err := buildProbeTransport(proto, proxy.Server, proxy.Username, proxy.Password, timeout)
	if err != nil {
		return CheckOutcome{Healthy: false, Err: err}
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
	}

	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checkURL, nil)
	if err != nil {
		return CheckOutcome{Healthy: false, Err: err}
	}
	resp, err := client.Do(req)
	latency := int(time.Since(start).Milliseconds())
	if err != nil {
		return CheckOutcome{Healthy: false, Latency: latency, Err: err}
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
	}()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 400 {
		return CheckOutcome{Healthy: false, Latency: latency, Err: fmt.Errorf("health check HTTP %d", resp.StatusCode)}
	}
	exitIP := extractExitIP(body)
	return CheckOutcome{Healthy: true, Latency: latency, ExitIP: exitIP}
}

func buildProbeTransport(proto models.ProxyProtocol, server, username, password string, timeout time.Duration) (*http.Transport, error) {
	if proto == models.ProxySOCKS5 || proto == models.ProxySOCKS5H {
		var auth *xproxy.Auth
		if username != "" {
			auth = &xproxy.Auth{User: username, Password: password}
		}
		baseDialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
		dialer, err := xproxy.SOCKS5("tcp", server, auth, baseDialer)
		if err != nil {
			return nil, fmt.Errorf("build socks5 probe dialer: %w", err)
		}
		tr := &http.Transport{
			DisableKeepAlives:   true,
			TLSHandshakeTimeout: timeout,
		}
		if ctxDialer, ok := dialer.(xproxy.ContextDialer); ok {
			tr.DialContext = ctxDialer.DialContext
		} else {
			tr.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
				return dialer.Dial(network, addr)
			}
		}
		return tr, nil
	}

	proxyURL, err := url.Parse(fmt.Sprintf("%s://%s", proto, server))
	if err != nil {
		return nil, fmt.Errorf("parse proxy url: %w", err)
	}
	if username != "" {
		proxyURL.User = url.UserPassword(username, password)
	}
	return &http.Transport{
		Proxy:               http.ProxyURL(proxyURL),
		DialContext:         (&net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: timeout,
		DisableKeepAlives:   true,
	}, nil
}

func extractExitIP(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	if ip := net.ParseIP(trimmed); ip != nil {
		return ip.String()
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]any
		if json.Unmarshal(body, &obj) == nil {
			for _, key := range []string{"ip", "origin", "query", "ipAddress"} {
				if raw, ok := obj[key].(string); ok {
					first := strings.TrimSpace(strings.Split(raw, ",")[0])
					if ip := net.ParseIP(first); ip != nil {
						return ip.String()
					}
				}
			}
		}
	}
	for _, line := range strings.Split(trimmed, "\n") {
		if strings.HasPrefix(line, "ip=") {
			cand := strings.TrimSpace(strings.TrimPrefix(line, "ip="))
			if ip := net.ParseIP(cand); ip != nil {
				return ip.String()
			}
		}
	}
	return ""
}
