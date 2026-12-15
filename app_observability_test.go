package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"flowpilot/internal/models"
	"flowpilot/internal/monitoring"
	"flowpilot/internal/plugin"
)

func TestObservabilitySnapshotAndEndpoints(t *testing.T) {
	app := &App{config: DefaultAppConfig(), monitor: monitoring.New(), plugins: plugin.NewRegistry()}
	app.config.MetricsAddr = "127.0.0.1:0"
	app.monitor.Steps().SetSlowThreshold(50 * time.Millisecond)
	app.monitor.RecordStep("task-a", "navigate", 0, 20*time.Millisecond, nil)
	app.monitor.RecordStep("task-a", "click", 1, 120*time.Millisecond, context.DeadlineExceeded)
	p := &plugin.Builtin{Spec: plugin.Manifest{ID: "obs", Name: "obs", Version: "1", Actions: []plugin.ActionSpec{{Name: "obs_action"}}}}
	if err := app.plugins.Register(context.Background(), p, ""); err != nil {
		t.Fatal(err)
	}

	snap := app.GetObservabilitySnapshot()
	if len(snap.Steps) != 2 || len(snap.SlowSteps) != 1 || snap.SlowSteps[0].TaskID != "task-a" {
		t.Fatalf("snapshot steps: %+v slow: %+v", snap.Steps, snap.SlowSteps)
	}
	if len(snap.Plugins.Plugins) != 1 || snap.Runtime.Goroutines == 0 || snap.Runtime.HeapMB <= 0 {
		t.Fatalf("snapshot plugins/runtime: %+v %+v", snap.Plugins, snap.Runtime)
	}

	app.startMetricsServer(context.Background())
	t.Cleanup(func() { app.stopMetricsServer(context.Background()) })
	base := "http://" + app.metricsAddress()

	resp, err := http.Get(base + "/api/observability")
	if err != nil {
		t.Fatal(err)
	}
	var decoded ObservabilitySnapshot
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(decoded.Steps) != 2 || decoded.Plugins.Plugins[0].ID != "obs" {
		t.Fatalf("/api/observability: %+v", decoded)
	}

	resp, err = http.Get(base + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{
		`flowpilot_step_duration_ms_count{action="click"} 1`,
		`flowpilot_step_errors_total{action="click"} 1`,
		`flowpilot_step_slow_total{action="click"} 1`,
		"flowpilot_plugins_loaded 1",
		"flowpilot_persistence_backpressure_total 0",
		"flowpilot_isolated_browsers_active 0",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("/metrics missing %q", want)
		}
	}
}

func TestAppRuntimeConfigBulkProxiesAndBatchIsolation(t *testing.T) {
	app := setupTestApp(t)
	cfg := RuntimeConfig{
		QueueConcurrency:      20,
		ProxyConcurrency:      20,
		BrowserPoolSize:       20,
		BrowserMaxTabs:        1,
		ProcessPerTask:        true,
		UniqueProxyPerProcess: true,
	}
	updated, err := app.UpdateRuntimeConfig(cfg)
	if err != nil {
		t.Fatalf("UpdateRuntimeConfig: %v", err)
	}
	if updated != cfg {
		t.Fatalf("UpdateRuntimeConfig = %+v, want %+v", updated, cfg)
	}
	if got := app.GetRuntimeConfig(); got != cfg {
		t.Fatalf("GetRuntimeConfig = %+v, want %+v", got, cfg)
	}

	bulk := make([]BulkProxyInput, 0, 20)
	for i := 0; i < 20; i++ {
		bulk = append(bulk, BulkProxyInput{
			Server:   fmt.Sprintf("127.0.0.1:%d", 32001+i),
			Protocol: "http",
			Username: "u1",
			Password: "secret",
			Geo:      "US",
		})
	}
	createdProxies, err := app.BulkAddProxies(bulk)
	if err != nil {
		t.Fatalf("BulkAddProxies: %v", err)
	}
	if len(createdProxies) != 20 {
		t.Fatalf("BulkAddProxies count = %d, want 20", len(createdProxies))
	}
	if createdProxies[0].Password == "secret" {
		t.Fatal("expected BulkAddProxies to mask credentials in response")
	}

	inputs := make([]models.BatchTaskInput, 0, 20)
	for i := 0; i < 20; i++ {
		inputs = append(inputs, models.BatchTaskInput{
			Name:     "Batch Task",
			URL:      "https://example.com",
			Steps:    validSteps(),
			Priority: 5,
		})
	}
	group, err := app.CreateBatchWithOptions(inputs, false, true, true)
	if err != nil {
		t.Fatalf("CreateBatchWithOptions: %v", err)
	}
	tasks, err := app.ListTasksByBatch(group.ID)
	if err != nil {
		t.Fatalf("ListTasksByBatch: %v", err)
	}
	if len(tasks) != 20 {
		t.Fatalf("batch task count = %d, want 20", len(tasks))
	}
	for i, tk := range tasks {
		if !tk.Proxy.Unique || !tk.IsolatedBrowser {
			t.Fatalf("task %d missing unique/isolated flags: proxy=%+v isolated=%v", i, tk.Proxy, tk.IsolatedBrowser)
		}
	}
}
