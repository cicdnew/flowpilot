package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"flowpilot/internal/models"
	"flowpilot/internal/proxy"
	"flowpilot/internal/proxyprovider"
	"flowpilot/internal/validation"

	"github.com/google/uuid"
)

type BulkProxyInput struct {
	Server               string `json:"server"`
	Protocol             string `json:"protocol,omitempty"`
	Username             string `json:"username,omitempty"`
	Password             string `json:"password,omitempty"`
	Geo                  string `json:"geo,omitempty"`
	MaxRequestsPerMinute int    `json:"maxRequestsPerMinute,omitempty"`
}

type ProxyCheckResult struct {
	Total     int `json:"total"`
	Healthy   int `json:"healthy"`
	Unhealthy int `json:"unhealthy"`
}

func (a *App) AddProxy(server, protocol, username, password, geo string) (*models.Proxy, error) {
	return a.AddProxyWithRateLimit(server, protocol, username, password, geo, 0)
}

func (a *App) AddProxyWithRateLimit(server, protocol, username, password, geo string, maxRequestsPerMinute int) (*models.Proxy, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	if err := validation.ValidateProxy(server, models.ProxyProtocol(protocol)); err != nil {
		return nil, fmt.Errorf("add proxy: %w", err)
	}
	if maxRequestsPerMinute < 0 {
		return nil, fmt.Errorf("add proxy: maxRequestsPerMinute must be >= 0")
	}

	p := models.Proxy{
		ID:                   uuid.New().String(),
		Server:               server,
		Protocol:             models.ProxyProtocol(protocol),
		Username:             username,
		Password:             password,
		Geo:                  strings.ToUpper(strings.TrimSpace(geo)),
		Status:               models.ProxyStatusUnknown,
		MaxRequestsPerMinute: maxRequestsPerMinute,
		CreatedAt:            time.Now(),
	}

	if err := a.db.CreateProxy(a.ctx, p); err != nil {
		return nil, fmt.Errorf("add proxy: %w", err)
	}
	return &p, nil
}

func (a *App) BulkAddProxies(inputs []BulkProxyInput) ([]models.Proxy, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return nil, fmt.Errorf("bulk add proxies: at least one proxy is required")
	}
	proxies := make([]models.Proxy, 0, len(inputs))
	for i, in := range inputs {
		proto := models.ProxyProtocol(strings.TrimSpace(in.Protocol))
		if proto == "" {
			proto = models.ProxyHTTP
		}
		if err := validation.ValidateProxy(in.Server, proto); err != nil {
			return nil, fmt.Errorf("proxy %d: %w", i, err)
		}
		if in.MaxRequestsPerMinute < 0 {
			return nil, fmt.Errorf("proxy %d: maxRequestsPerMinute must be >= 0", i)
		}
		proxies = append(proxies, models.Proxy{
			ID:                   uuid.New().String(),
			Server:               in.Server,
			Protocol:             proto,
			Username:             in.Username,
			Password:             in.Password,
			Geo:                  strings.ToUpper(strings.TrimSpace(in.Geo)),
			Status:               models.ProxyStatusUnknown,
			MaxRequestsPerMinute: in.MaxRequestsPerMinute,
			CreatedAt:            time.Now(),
		})
	}
	if err := a.db.BulkCreateProxies(a.ctx, proxies); err != nil {
		return nil, fmt.Errorf("bulk add proxies: %w", err)
	}
	for i := range proxies {
		proxies[i].Username = maskCredential(proxies[i].Username)
		proxies[i].Password = maskCredential(proxies[i].Password)
	}
	return proxies, nil
}

// BulkImportProxyText parses ANY common proxy text/JSON/CSV format and inserts in a single transaction.
func (a *App) BulkImportProxyText(rawText, defaultProtocol, defaultGeo string) ([]models.Proxy, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	items, _, err := proxyprovider.ParseProxies([]byte(rawText), proxyprovider.FormatAuto, defaultProtocol, "", "", defaultGeo)
	if err != nil {
		return nil, fmt.Errorf("parse proxy import: %w", err)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("no valid proxies found in input")
	}
	now := time.Now()
	proxies := make([]models.Proxy, 0, len(items))
	for _, item := range items {
		if err := validation.ValidateProxy(item.Server, item.Protocol); err != nil {
			continue
		}
		proxies = append(proxies, models.Proxy{
			ID:        uuid.New().String(),
			Server:    item.Server,
			Protocol:  item.Protocol,
			Username:  item.Username,
			Password:  item.Password,
			Geo:       strings.ToUpper(strings.TrimSpace(item.Geo)),
			City:      strings.TrimSpace(item.City),
			ProxyType: item.ProxyType,
			Status:    models.ProxyStatusUnknown,
			Latency:   item.Latency,
			CreatedAt: now,
		})
	}
	if len(proxies) == 0 {
		return nil, fmt.Errorf("no valid proxies passed validation")
	}
	if err := a.db.BulkCreateProxies(a.ctx, proxies); err != nil {
		return nil, fmt.Errorf("bulk import proxies: %w", err)
	}
	for i := range proxies {
		proxies[i].Username = maskCredential(proxies[i].Username)
		proxies[i].Password = maskCredential(proxies[i].Password)
	}
	return proxies, nil
}

// TestSingleProxy probes one proxy in the pool and returns latency and exit IP.
func (a *App) TestSingleProxy(id string) (models.ProviderTestResult, error) {
	if err := a.ready(); err != nil {
		return models.ProviderTestResult{}, err
	}
	proxies, err := a.db.ListProxies(a.ctx)
	if err != nil {
		return models.ProviderTestResult{}, err
	}
	for _, p := range proxies {
		if p.ID != id {
			continue
		}
		checkURL := "https://api.ipify.org?format=json"
		if a.proxyManager != nil {
			if cfgURL := a.proxyManager.GetConfig().HealthCheckURL; cfgURL != "" {
				checkURL = cfgURL
			}
		}
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		outcome := proxy.ProbeProxy(ctx, p, checkURL, 10*time.Second)
		status := models.ProxyStatusUnhealthy
		if outcome.Healthy {
			status = models.ProxyStatusHealthy
		}
		_ = a.db.UpdateProxyHealthWithIP(a.ctx, p.ID, status, outcome.Latency, outcome.ExitIP)
		res := models.ProviderTestResult{
			OK:          outcome.Healthy,
			LatencyMs:   int64(outcome.Latency),
			ExitIP:      outcome.ExitIP,
			Country:     p.Geo,
			SampleProxy: p.Server,
		}
		if outcome.Healthy {
			res.Message = fmt.Sprintf("Healthy · %dms", outcome.Latency)
			if outcome.ExitIP != "" {
				res.Message += fmt.Sprintf(" · Exit %s", outcome.ExitIP)
			}
		} else if outcome.Err != nil {
			res.Error = outcome.Err.Error()
		}
		return res, nil
	}
	return models.ProviderTestResult{}, fmt.Errorf("proxy %s not found", id)
}

func (a *App) CheckProxiesHealth() (ProxyCheckResult, error) {
	if err := a.ready(); err != nil {
		return ProxyCheckResult{}, err
	}
	if a.proxyManager == nil {
		return ProxyCheckResult{}, fmt.Errorf("proxy manager unavailable")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	if err := a.proxyManager.CheckAllProxies(ctx); err != nil {
		return ProxyCheckResult{}, err
	}
	proxies, err := a.db.ListProxies(a.ctx)
	if err != nil {
		return ProxyCheckResult{}, err
	}
	res := ProxyCheckResult{Total: len(proxies)}
	for _, p := range proxies {
		switch p.Status {
		case models.ProxyStatusHealthy:
			res.Healthy++
		case models.ProxyStatusUnhealthy:
			res.Unhealthy++
		}
	}
	return res, nil
}

func (a *App) CheckProxyHealth(id string) (*models.Proxy, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	if a.proxyManager == nil {
		return nil, fmt.Errorf("proxy manager unavailable")
	}
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("check proxy health: id is required")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	if err := a.proxyManager.CheckProxyByID(ctx, id); err != nil {
		return nil, err
	}
	proxies, err := a.ListProxies()
	if err != nil {
		return nil, err
	}
	for i := range proxies {
		if proxies[i].ID == id {
			p := proxies[i]
			return &p, nil
		}
	}
	return nil, fmt.Errorf("proxy %s not found", id)
}

func (a *App) ListProxies() ([]models.Proxy, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	proxies, err := a.db.ListProxies(a.ctx)
	if err != nil {
		return nil, err
	}
	var localStats map[string]int
	if a.localProxyManager != nil {
		localStats = a.localProxyManager.EndpointStatsByProxy(proxies)
	}
	var reservations map[string]int
	if a.proxyManager != nil {
		reservations = a.proxyManager.ActiveReservationCounts()
	}
	for i := range proxies {
		if a.localProxyManager != nil {
			proxies[i].LocalEndpoint = a.localProxyManager.EndpointAddr(proxies[i].ToProxyConfig())
			proxies[i].LocalEndpointOn = proxies[i].LocalEndpoint != ""
			proxies[i].LocalAuthEnabled = proxies[i].LocalEndpointOn
			proxies[i].ActiveLocalUsers = localStats[proxies[i].ID]
		}
		if reservations != nil {
			proxies[i].ActiveReservations = reservations[proxies[i].ID]
		}
		proxies[i].Username = maskCredential(proxies[i].Username)
		proxies[i].Password = maskCredential(proxies[i].Password)
	}
	return proxies, nil
}

func (a *App) ListProxyCountryStats() ([]models.ProxyCountryStats, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	proxies, err := a.db.ListProxies(a.ctx)
	if err != nil {
		return nil, err
	}
	activeLocalEndpoints := map[string]int(nil)
	if a.localProxyManager != nil {
		activeLocalEndpoints = a.localProxyManager.EndpointStatsByProxy(proxies)
	}
	if a.proxyManager == nil {
		return nil, fmt.Errorf("proxy manager unavailable")
	}
	return a.proxyManager.CountryStats(proxies, activeLocalEndpoints), nil
}

// validateProxyRoutingPreset validates proxy routing preset parameters (S3776)
func (a *App) validateProxyRoutingPreset(preset *models.ProxyRoutingPreset) error {
	if preset.Name == "" {
		return fmt.Errorf("preset name is required")
	}
	if preset.Fallback == "" {
		preset.Fallback = models.ProxyFallbackStrict
	} else if !isValidProxyFallback(preset.Fallback) {
		return fmt.Errorf("invalid fallback value %q; must be one of: strict, any_healthy, direct", preset.Fallback)
	}
	if preset.RandomByCountry && preset.Country == "" {
		return fmt.Errorf("country is required for random-by-country presets")
	}
	return nil
}

// isValidProxyFallback checks if a fallback value is valid (S1192)
func isValidProxyFallback(fallback models.ProxyRoutingFallback) bool {
	switch fallback {
	case models.ProxyFallbackStrict, models.ProxyFallbackAny, models.ProxyFallbackDirect:
		return true
	default:
		return false
	}
}

func (a *App) CreateProxyRoutingPreset(name, country, fallback string, randomByCountry bool) (*models.ProxyRoutingPreset, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	preset := models.ProxyRoutingPreset{
		ID:              uuid.New().String(),
		Name:            strings.TrimSpace(name),
		Country:         strings.ToUpper(strings.TrimSpace(country)),
		Fallback:        models.ProxyRoutingFallback(strings.TrimSpace(fallback)),
		RandomByCountry: randomByCountry,
		CreatedAt:       time.Now(),
	}
	if err := a.validateProxyRoutingPreset(&preset); err != nil {
		return nil, err
	}
	if err := a.db.CreateProxyRoutingPreset(a.ctx, preset); err != nil {
		return nil, err
	}
	return &preset, nil
}

func (a *App) ListProxyRoutingPresets() ([]models.ProxyRoutingPreset, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	return a.db.ListProxyRoutingPresets(a.ctx)
}

func (a *App) DeleteProxyRoutingPreset(id string) error {
	if err := a.ready(); err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("preset id is required")
	}
	return a.db.DeleteProxyRoutingPreset(a.ctx, id)
}

func (a *App) GetLocalProxyGatewayStats() (models.LocalProxyGatewayStats, error) {
	if err := a.ready(); err != nil {
		return models.LocalProxyGatewayStats{}, err
	}
	if a.localProxyManager == nil {
		return models.LocalProxyGatewayStats{}, fmt.Errorf("local proxy manager unavailable")
	}
	return a.localProxyManager.Stats(), nil
}

func maskCredential(s string) string {
	runes := []rune(s)
	if len(runes) <= 2 {
		return strings.Repeat("*", len(runes))
	}
	return string(runes[0]) + strings.Repeat("*", len(runes)-2) + string(runes[len(runes)-1])
}

func (a *App) DeleteProxy(id string) error {
	if err := a.ready(); err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("delete proxy: id is required")
	}
	return a.db.DeleteProxy(a.ctx, id)
}
