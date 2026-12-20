package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"flowpilot/internal/models"
	"flowpilot/internal/proxyprovider"
)

func TestAppProxyProviderCatalogAndQuickSetup(t *testing.T) {
	app := setupTestApp(t)
	app.proxyProviderSvc = proxyprovider.NewService(app.db, app.proxyManager)
	t.Cleanup(func() { app.proxyProviderSvc.Stop() })

	stats := app.GetProxyProviderCatalogStats()
	if stats.Total < 100 {
		t.Fatalf("expected 100+ providers, got %d", stats.Total)
	}
	if stats.ZeroKey < 10 {
		t.Fatalf("expected >=10 zero-key free presets, got %d", stats.ZeroKey)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("198.51.100.10:8080\n198.51.100.11:8080\n"))
	}))
	defer srv.Close()

	res, err := app.QuickSetupProxyProvider(ProxyProviderInput{
		PresetID:       "monosans-free",
		Name:           "Test Free Feed",
		SetupMode:      "api_sync",
		AuthType:       "none",
		APIURL:         srv.URL,
		Protocol:       "http",
		ResponseFormat: "plain_text",
	})
	if err != nil {
		t.Fatalf("QuickSetupProxyProvider: %v", err)
	}
	if res.Added != 2 {
		t.Fatalf("expected 2 added proxies, got %+v", res)
	}

	views, err := app.ListConfiguredProxyProviders()
	if err != nil {
		t.Fatalf("ListConfiguredProxyProviders: %v", err)
	}
	if len(views) != 1 || views[0].TotalProxies != 2 {
		t.Fatalf("unexpected provider views: %+v", views)
	}

	if err := app.ToggleProxyProvider(views[0].ID, false); err != nil {
		t.Fatalf("ToggleProxyProvider: %v", err)
	}

	if err := app.DeleteProxyProvider(views[0].ID, true); err != nil {
		t.Fatalf("DeleteProxyProvider: %v", err)
	}

	proxies, err := app.ListProxies()
	if err != nil {
		t.Fatalf("ListProxies: %v", err)
	}
	if len(proxies) != 0 {
		t.Fatalf("expected proxies removed with provider, got %d", len(proxies))
	}
}

func TestAppProxyProviderMasksSecretsAndPreservesOnEdit(t *testing.T) {
	app := setupTestApp(t)

	saved, err := app.SaveProxyProvider(ProxyProviderInput{
		PresetID:     "dataimpulse",
		Username:     "alice-secret",
		Password:     "super-password",
		Country:      "us",
		SessionCount: 3,
	})
	if err != nil {
		t.Fatalf("SaveProxyProvider: %v", err)
	}
	if saved.Password == "super-password" || !saved.HasPassword {
		t.Fatalf("expected masked password, got %q (has=%v)", saved.Password, saved.HasPassword)
	}

	updated, err := app.SaveProxyProvider(ProxyProviderInput{
		ID:           saved.ID,
		PresetID:     "dataimpulse",
		Country:      "de",
		SessionCount: 4,
	})
	if err != nil {
		t.Fatalf("SaveProxyProvider update: %v", err)
	}
	if updated.Country != "DE" || updated.SessionCount != 4 || !updated.HasPassword {
		t.Fatalf("unexpected updated view: %+v", updated)
	}

	raw, err := app.db.GetProxyProvider(app.ctx, saved.ID)
	if err != nil {
		t.Fatalf("GetProxyProvider: %v", err)
	}
	if raw.Password != "super-password" || raw.Username != "alice-secret" {
		t.Fatalf("expected secrets preserved on edit, got user=%q pass=%q", raw.Username, raw.Password)
	}
}

func TestAppBulkImportProxyTextUniversal(t *testing.T) {
	app := setupTestApp(t)

	input := "198.51.100.1:8080:u1:p1\nsocks5://u2:p2@198.51.100.2:1080|DE\n198.51.100.3:3128"
	created, err := app.BulkImportProxyText(input, "http", "US")
	if err != nil {
		t.Fatalf("BulkImportProxyText: %v", err)
	}
	if len(created) != 3 {
		t.Fatalf("expected 3 created proxies, got %d", len(created))
	}
	if created[1].Geo != "DE" || created[1].Protocol != models.ProxySOCKS5 {
		t.Fatalf("unexpected second proxy: %+v", created[1])
	}
}

func TestAppProxyEngineSettings(t *testing.T) {
	app := setupTestApp(t)

	cfg, err := app.UpdateProxyEngineSettings(models.ProxyEngineSettings{
		ProxyMode:              models.ProxyModeAuto,
		Strategy:               models.RotationWeightedBest,
		HealthCheckURL:         "https://api.ipify.org?format=json",
		HealthCheckInterval:    45,
		HealthCheckConcurrency: 80,
		MaxFailures:            3,
		CooldownSeconds:        90,
		AutoRotateOnFail:       true,
		AutoSyncEnabled:        true,
	})
	if err != nil {
		t.Fatalf("UpdateProxyEngineSettings: %v", err)
	}
	if cfg.HealthCheckConcurrency != 80 || cfg.ProxyMode != models.ProxyModeAuto || cfg.Strategy != models.RotationWeightedBest {
		t.Fatalf("unexpected settings: %+v", cfg)
	}
}
