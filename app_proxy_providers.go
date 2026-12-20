package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"flowpilot/internal/models"
	"flowpilot/internal/proxyprovider"

	"github.com/google/uuid"
)

// ProxyProviderView returns a configured provider with masked credentials and live pool counts.
type ProxyProviderView struct {
	models.ProxyProviderConfig
	HasAPIKey      bool `json:"hasApiKey"`
	HasUsername    bool `json:"hasUsername"`
	HasPassword    bool `json:"hasPassword"`
	TotalProxies   int  `json:"totalProxies"`
	HealthyProxies int  `json:"healthyProxies"`
}

// ProxyProviderInput is the frontend payload for creating, updating, or testing a provider.
type ProxyProviderInput struct {
	ID              string `json:"id,omitempty"`
	PresetID        string `json:"presetId"`
	Name            string `json:"name,omitempty"`
	SetupMode       string `json:"setupMode,omitempty"`
	Enabled         *bool  `json:"enabled,omitempty"`
	AuthType        string `json:"authType,omitempty"`
	AuthHeaderName  string `json:"authHeaderName,omitempty"`
	AuthQueryParam  string `json:"authQueryParam,omitempty"`
	APIURL          string `json:"apiUrl,omitempty"`
	APIKey          string `json:"apiKey,omitempty"`
	Username        string `json:"username,omitempty"`
	Password        string `json:"password,omitempty"`
	GatewayHost     string `json:"gatewayHost,omitempty"`
	GatewayPort     int    `json:"gatewayPort,omitempty"`
	Protocol        string `json:"protocol,omitempty"`
	ProxyType       string `json:"proxyType,omitempty"`
	Country         string `json:"country,omitempty"`
	City            string `json:"city,omitempty"`
	SessionCount    int    `json:"sessionCount,omitempty"`
	SessionTTL      string `json:"sessionTtl,omitempty"`
	ResponseFormat  string `json:"responseFormat,omitempty"`
	HTTPMethod      string `json:"httpMethod,omitempty"`
	RequestBody     string `json:"requestBody,omitempty"`
	AutoSyncMinutes int    `json:"autoSyncMinutes,omitempty"`
	CustomTemplate  string `json:"customTemplate,omitempty"`
}

// ProxyProviderCatalogStats summarizes the built-in catalog counts for UI badges.
type ProxyProviderCatalogStats struct {
	Total      int            `json:"total"`
	ZeroKey    int            `json:"zeroKey"`
	APISync    int            `json:"apiSync"`
	Gateway    int            `json:"gateway"`
	Categories map[string]int `json:"categories"`
}

func (a *App) ListProxyProviderPresets(query, category, tier, setupMode string) []proxyprovider.ProviderPreset {
	return proxyprovider.FilterPresets(query, category, tier, setupMode)
}

func (a *App) GetProxyProviderCatalogStats() ProxyProviderCatalogStats {
	presets := proxyprovider.AllPresets()
	stats := ProxyProviderCatalogStats{
		Total:      len(presets),
		Categories: make(map[string]int),
	}
	for _, p := range presets {
		stats.Categories[p.Category]++
		if p.OneClickZeroKey {
			stats.ZeroKey++
		}
		if p.SetupMode == proxyprovider.SetupAPISync {
			stats.APISync++
		} else if p.SetupMode == proxyprovider.SetupGateway {
			stats.Gateway++
		}
	}
	return stats
}

func toProviderView(cfg models.ProxyProviderConfig, counts [2]int) ProxyProviderView {
	hasKey := cfg.APIKey != ""
	hasUser := cfg.Username != ""
	hasPass := cfg.Password != ""
	cfg.APIKey = maskCredential(cfg.APIKey)
	cfg.Username = maskCredential(cfg.Username)
	cfg.Password = maskCredential(cfg.Password)
	return ProxyProviderView{
		ProxyProviderConfig: cfg,
		HasAPIKey:           hasKey,
		HasUsername:         hasUser,
		HasPassword:         hasPass,
		TotalProxies:        counts[0],
		HealthyProxies:      counts[1],
	}
}

func (a *App) ListConfiguredProxyProviders() ([]ProxyProviderView, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	providers, err := a.db.ListProxyProviders(a.ctx)
	if err != nil {
		return nil, err
	}
	counts, err := a.db.CountProxiesByProvider(a.ctx)
	if err != nil {
		counts = map[string][2]int{}
	}
	views := make([]ProxyProviderView, 0, len(providers))
	for _, p := range providers {
		views = append(views, toProviderView(p, counts[p.ID]))
	}
	return views, nil
}

func (a *App) buildProviderConfig(in ProxyProviderInput, existing *models.ProxyProviderConfig) (models.ProxyProviderConfig, error) {
	preset := proxyprovider.LookupPreset(in.PresetID)
	now := time.Now()
	cfg := models.ProxyProviderConfig{
		ID:        uuid.New().String(),
		PresetID:  strings.TrimSpace(in.PresetID),
		Enabled:   true,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if existing != nil {
		cfg = *existing
		cfg.UpdatedAt = now
		if in.PresetID != "" {
			cfg.PresetID = strings.TrimSpace(in.PresetID)
		}
	}
	if cfg.PresetID == "" {
		cfg.PresetID = "custom-rest-api"
	}
	if preset == nil && existing == nil && strings.TrimSpace(in.Name) == "" {
		return cfg, fmt.Errorf("unknown provider preset %q", cfg.PresetID)
	}

	if preset != nil {
		if cfg.Name == "" {
			cfg.Name = preset.Name
		}
		if cfg.Category == "" {
			cfg.Category = preset.Category
		}
		if cfg.SetupMode == "" {
			cfg.SetupMode = string(preset.SetupMode)
		}
		if cfg.AuthType == "" {
			cfg.AuthType = string(preset.AuthType)
		}
		if cfg.AuthHeaderName == "" {
			cfg.AuthHeaderName = preset.AuthHeaderName
		}
		if cfg.AuthQueryParam == "" {
			cfg.AuthQueryParam = preset.AuthQueryParam
		}
		if cfg.APIURL == "" {
			cfg.APIURL = preset.APIEndpoint
		}
		if cfg.GatewayHost == "" {
			cfg.GatewayHost = preset.GatewayHost
		}
		if cfg.GatewayPort == 0 {
			cfg.GatewayPort = preset.GatewayPort
		}
		if cfg.Protocol == "" {
			cfg.Protocol = preset.GatewayProtocol
		}
		if cfg.ResponseFormat == "" {
			cfg.ResponseFormat = string(preset.ResponseFormat)
		}
		if cfg.HTTPMethod == "" {
			cfg.HTTPMethod = preset.HTTPMethod
		}
		if cfg.RequestBody == "" {
			cfg.RequestBody = preset.RequestBody
		}
		if cfg.ProxyType == "" && len(preset.ProxyTypes) > 0 {
			cfg.ProxyType = preset.ProxyTypes[0]
		}
	}

	if v := strings.TrimSpace(in.Name); v != "" {
		cfg.Name = v
	}
	if v := strings.TrimSpace(in.SetupMode); v != "" {
		cfg.SetupMode = v
	}
	if in.Enabled != nil {
		cfg.Enabled = *in.Enabled
	}
	if v := strings.TrimSpace(in.AuthType); v != "" {
		cfg.AuthType = v
	}
	if in.AuthHeaderName != "" {
		cfg.AuthHeaderName = strings.TrimSpace(in.AuthHeaderName)
	}
	if in.AuthQueryParam != "" {
		cfg.AuthQueryParam = strings.TrimSpace(in.AuthQueryParam)
	}
	if in.APIURL != "" {
		cfg.APIURL = strings.TrimSpace(in.APIURL)
	}
	if in.GatewayHost != "" {
		cfg.GatewayHost = strings.TrimSpace(in.GatewayHost)
	}
	if in.GatewayPort > 0 {
		cfg.GatewayPort = in.GatewayPort
	}
	if v := strings.TrimSpace(in.Protocol); v != "" {
		cfg.Protocol = strings.ToLower(v)
	}
	if cfg.Protocol == "" {
		cfg.Protocol = "http"
	}
	if v := strings.TrimSpace(in.ProxyType); v != "" {
		cfg.ProxyType = v
	}
	cfg.Country = strings.ToUpper(strings.TrimSpace(in.Country))
	cfg.City = strings.TrimSpace(in.City)
	if in.SessionCount > 0 {
		cfg.SessionCount = in.SessionCount
	} else if cfg.SessionCount <= 0 {
		cfg.SessionCount = 1
	}
	if cfg.SessionCount > 200 {
		cfg.SessionCount = 200
	}
	if v := strings.TrimSpace(in.SessionTTL); v != "" {
		cfg.SessionTTL = v
	}
	if v := strings.TrimSpace(in.ResponseFormat); v != "" {
		cfg.ResponseFormat = v
	}
	if cfg.ResponseFormat == "" {
		cfg.ResponseFormat = string(proxyprovider.FormatAuto)
	}
	if v := strings.TrimSpace(in.HTTPMethod); v != "" {
		cfg.HTTPMethod = strings.ToUpper(v)
	}
	if in.RequestBody != "" {
		cfg.RequestBody = in.RequestBody
	}
	if in.AutoSyncMinutes >= 0 {
		cfg.AutoSyncMinutes = in.AutoSyncMinutes
	}
	if in.CustomTemplate != "" {
		cfg.CustomTemplate = strings.TrimSpace(in.CustomTemplate)
	}

	// Preserve existing secrets if frontend sends blank or masked value on edit.
	if in.APIKey != "" && (existing == nil || in.APIKey != maskCredential(existing.APIKey)) {
		cfg.APIKey = strings.TrimSpace(in.APIKey)
	}
	if in.Username != "" && (existing == nil || in.Username != maskCredential(existing.Username)) {
		cfg.Username = strings.TrimSpace(in.Username)
	}
	if in.Password != "" && (existing == nil || in.Password != maskCredential(existing.Password)) {
		cfg.Password = in.Password
	}
	return cfg, nil
}

func (a *App) SaveProxyProvider(in ProxyProviderInput) (*ProxyProviderView, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	var existing *models.ProxyProviderConfig
	if id := strings.TrimSpace(in.ID); id != "" {
		found, err := a.db.GetProxyProvider(a.ctx, id)
		if err != nil {
			return nil, err
		}
		existing = found
	}
	cfg, err := a.buildProviderConfig(in, existing)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if err := a.db.UpdateProxyProvider(a.ctx, cfg); err != nil {
			return nil, err
		}
	} else {
		if err := a.db.CreateProxyProvider(a.ctx, cfg); err != nil {
			return nil, err
		}
	}
	counts, _ := a.db.CountProxiesByProvider(a.ctx)
	view := toProviderView(cfg, counts[cfg.ID])
	return &view, nil
}

// QuickSetupProxyProvider saves a provider from a preset and immediately syncs its proxies in 1 click.
func (a *App) QuickSetupProxyProvider(in ProxyProviderInput) (*models.ProviderSyncResult, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	if a.proxyProviderSvc == nil {
		return nil, fmt.Errorf("proxy provider service unavailable")
	}
	view, err := a.SaveProxyProvider(in)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 45*time.Second)
	defer cancel()
	runCheck := view.SetupMode == string(proxyprovider.SetupAPISync)
	res, err := a.proxyProviderSvc.SyncProvider(ctx, view.ID, runCheck)
	if err != nil {
		return &res, err
	}
	return &res, nil
}

func (a *App) TestProxyProviderInput(in ProxyProviderInput) (models.ProviderTestResult, error) {
	if err := a.ready(); err != nil {
		return models.ProviderTestResult{}, err
	}
	if a.proxyProviderSvc == nil {
		return models.ProviderTestResult{}, fmt.Errorf("proxy provider service unavailable")
	}
	var existing *models.ProxyProviderConfig
	if id := strings.TrimSpace(in.ID); id != "" {
		if found, err := a.db.GetProxyProvider(a.ctx, id); err == nil {
			existing = found
		}
	}
	cfg, err := a.buildProviderConfig(in, existing)
	if err != nil {
		return models.ProviderTestResult{OK: false, Error: err.Error()}, nil
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	return a.proxyProviderSvc.TestProvider(ctx, cfg, a.config.HealthCheckURL), nil
}

func (a *App) TestConfiguredProxyProvider(id string) (models.ProviderTestResult, error) {
	if err := a.ready(); err != nil {
		return models.ProviderTestResult{}, err
	}
	if a.proxyProviderSvc == nil {
		return models.ProviderTestResult{}, fmt.Errorf("proxy provider service unavailable")
	}
	cfg, err := a.db.GetProxyProvider(a.ctx, strings.TrimSpace(id))
	if err != nil {
		return models.ProviderTestResult{}, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	return a.proxyProviderSvc.TestProvider(ctx, *cfg, a.config.HealthCheckURL), nil
}

func (a *App) SyncProxyProvider(id string, runHealthCheck bool) (models.ProviderSyncResult, error) {
	if err := a.ready(); err != nil {
		return models.ProviderSyncResult{}, err
	}
	if a.proxyProviderSvc == nil {
		return models.ProviderSyncResult{}, fmt.Errorf("proxy provider service unavailable")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
	defer cancel()
	return a.proxyProviderSvc.SyncProvider(ctx, strings.TrimSpace(id), runHealthCheck)
}

func (a *App) SyncAllProxyProviders(runHealthCheck bool) ([]models.ProviderSyncResult, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	if a.proxyProviderSvc == nil {
		return nil, fmt.Errorf("proxy provider service unavailable")
	}
	providers, err := a.db.ListProxyProviders(a.ctx)
	if err != nil {
		return nil, err
	}
	results := make([]models.ProviderSyncResult, 0, len(providers))
	for _, p := range providers {
		if !p.Enabled {
			continue
		}
		ctx, cancel := context.WithTimeout(a.ctx, 45*time.Second)
		res, _ := a.proxyProviderSvc.SyncProvider(ctx, p.ID, runHealthCheck)
		cancel()
		results = append(results, res)
	}
	return results, nil
}

func (a *App) ToggleProxyProvider(id string, enabled bool) error {
	if err := a.ready(); err != nil {
		return err
	}
	return a.db.SetProxyProviderEnabled(a.ctx, strings.TrimSpace(id), enabled)
}

func (a *App) DeleteProxyProvider(id string, removeProxies bool) error {
	if err := a.ready(); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return fmt.Errorf("provider id is required")
	}
	if removeProxies {
		if _, err := a.db.DeleteProxiesByProvider(a.ctx, trimmed); err != nil {
			return err
		}
	}
	return a.db.DeleteProxyProvider(a.ctx, trimmed)
}

func (a *App) GetProxyEngineSettings() models.ProxyEngineSettings {
	a.configMu.Lock()
	defer a.configMu.Unlock()
	mode := models.ProxyMode(a.config.ProxyMode)
	if mode == "" {
		mode = models.ProxyModeAuto
	}
	strategy := models.RotationStrategy(a.config.ProxyStrategy)
	if strategy == "" {
		strategy = models.RotationWeightedBest
	}
	conc := a.config.HealthCheckConcurrency
	if conc <= 0 {
		conc = 50
	}
	interval := a.config.HealthCheckInterval
	if interval <= 0 {
		interval = 30
	}
	maxFail := a.config.MaxProxyFailures
	if maxFail <= 0 {
		maxFail = 2
	}
	return models.ProxyEngineSettings{
		ProxyMode:              mode,
		Strategy:               strategy,
		HealthCheckURL:         a.config.HealthCheckURL,
		HealthCheckInterval:    interval,
		HealthCheckConcurrency: conc,
		MaxFailures:            maxFail,
		CooldownSeconds:        a.config.ProxyCooldownSeconds,
		AutoRotateOnFail:       a.config.AutoRotateOnFail,
		AutoSyncEnabled:        a.config.ProxyAutoSyncEnabled,
	}
}

func (a *App) UpdateProxyEngineSettings(settings models.ProxyEngineSettings) (models.ProxyEngineSettings, error) {
	if err := a.ready(); err != nil {
		return models.ProxyEngineSettings{}, err
	}
	switch settings.ProxyMode {
	case models.ProxyModeAuto, models.ProxyModeGateway, models.ProxyModeDirect:
	default:
		return models.ProxyEngineSettings{}, fmt.Errorf("proxyMode must be auto, gateway, or direct")
	}
	switch settings.Strategy {
	case models.RotationRoundRobin, models.RotationRandom, models.RotationLeastUsed, models.RotationLowestLatency, models.RotationWeightedBest:
	default:
		return models.ProxyEngineSettings{}, fmt.Errorf("invalid rotation strategy %q", settings.Strategy)
	}
	if settings.HealthCheckInterval < 5 || settings.HealthCheckInterval > 3600 {
		return models.ProxyEngineSettings{}, fmt.Errorf("healthCheckInterval must be between 5 and 3600 seconds")
	}
	if settings.HealthCheckConcurrency < 1 || settings.HealthCheckConcurrency > 200 {
		return models.ProxyEngineSettings{}, fmt.Errorf("healthCheckConcurrency must be between 1 and 200")
	}
	if settings.MaxFailures < 1 || settings.MaxFailures > 20 {
		return models.ProxyEngineSettings{}, fmt.Errorf("maxFailures must be between 1 and 20")
	}
	if settings.CooldownSeconds < 0 || settings.CooldownSeconds > 3600 {
		return models.ProxyEngineSettings{}, fmt.Errorf("cooldownSeconds must be between 0 and 3600")
	}

	a.configMu.Lock()
	a.config.ProxyMode = string(settings.ProxyMode)
	a.config.ProxyStrategy = string(settings.Strategy)
	a.config.HealthCheckInterval = settings.HealthCheckInterval
	a.config.HealthCheckConcurrency = settings.HealthCheckConcurrency
	a.config.MaxProxyFailures = settings.MaxFailures
	a.config.ProxyCooldownSeconds = settings.CooldownSeconds
	if strings.TrimSpace(settings.HealthCheckURL) != "" {
		a.config.HealthCheckURL = strings.TrimSpace(settings.HealthCheckURL)
	}
	a.config.AutoRotateOnFail = settings.AutoRotateOnFail
	a.config.ProxyAutoSyncEnabled = settings.AutoSyncEnabled
	configPath := a.configPath
	fullCopy := a.config
	a.configMu.Unlock()

	if a.runner != nil {
		a.runner.SetProxyMode(settings.ProxyMode)
	}
	if a.proxyManager != nil {
		a.proxyManager.SetConfig(models.ProxyPoolConfig{
			Strategy:               settings.Strategy,
			HealthCheckInterval:    settings.HealthCheckInterval,
			HealthCheckConcurrency: settings.HealthCheckConcurrency,
			MaxFailures:            settings.MaxFailures,
			CooldownSeconds:        settings.CooldownSeconds,
			HealthCheckURL:         fullCopy.HealthCheckURL,
		})
	}
	if configPath != "" {
		if raw, err := json.MarshalIndent(fullCopy, "", "  "); err == nil {
			_ = os.WriteFile(configPath, raw, 0o600)
			if info, statErr := os.Stat(configPath); statErr == nil {
				a.configMu.Lock()
				a.configModTime = info.ModTime()
				a.configMu.Unlock()
			}
		}
	}
	return a.GetProxyEngineSettings(), nil
}
