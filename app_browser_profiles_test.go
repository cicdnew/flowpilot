package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"flowpilot/internal/models"
)

func requireHeadedChrome(t *testing.T) {
	t.Helper()
	requireChromeForMCP(t)
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("no X11/Wayland display available for headed Chrome test")
	}
}

func TestAppBrowserProfileSeedConfigAndCRUD(t *testing.T) {
	dataDir := t.TempDir()
	startWithDataDir := func() *App {
		a := NewApp()
		a.noGUI = true
		a.dataDirOverride = dataDir
		ctx, cancel := context.WithCancel(context.Background())
		a.startup(ctx)
		if a.initErr != nil {
			cancel()
			t.Fatalf("startup: %v", a.initErr)
		}
		t.Cleanup(func() {
			a.cleanup()
			cancel()
		})
		return a
	}

	a := startWithDataDir()
	cfg := a.GetBrowserProfileSeedConfig()
	if !cfg.SeedIsolatedHistory || cfg.SeedFullProfile || cfg.DefaultBrowserProfile != "default" {
		t.Fatalf("unexpected default seed config: %+v", cfg)
	}

	prof, err := a.CreateBrowserProfile("Warmup US")
	if err != nil {
		t.Fatalf("CreateBrowserProfile: %v", err)
	}
	if prof.ID == "" || prof.Name != "Warmup US" {
		t.Fatalf("unexpected created profile: %+v", prof)
	}

	updatedCfg, err := a.UpdateBrowserProfileSeedConfig(BrowserProfileSeedConfig{
		SeedIsolatedHistory:   true,
		SeedFullProfile:       true,
		DefaultBrowserProfile: prof.ID,
	})
	if err != nil {
		t.Fatalf("UpdateBrowserProfileSeedConfig: %v", err)
	}
	if !updatedCfg.SeedFullProfile || updatedCfg.DefaultBrowserProfile != prof.ID {
		t.Fatalf("unexpected updated seed config: %+v", updatedCfg)
	}

	// Verify persistence across App restart on same dataDir
	restarted := startWithDataDir()
	persisted := restarted.GetBrowserProfileSeedConfig()
	if persisted != updatedCfg {
		t.Fatalf("persisted config mismatch: got %+v, want %+v", persisted, updatedCfg)
	}

	profiles, err := restarted.ListBrowserProfiles()
	if err != nil {
		t.Fatalf("ListBrowserProfiles: %v", err)
	}
	if len(profiles) < 2 {
		t.Fatalf("expected at least 2 profiles, got %d", len(profiles))
	}

	if err := restarted.SetDefaultBrowserProfile("default"); err != nil {
		t.Fatalf("SetDefaultBrowserProfile: %v", err)
	}
	if err := restarted.DeleteBrowserProfile(prof.ID); err != nil {
		t.Fatalf("DeleteBrowserProfile: %v", err)
	}
	if err := restarted.DeleteBrowserProfile("default"); err == nil {
		t.Fatal("deleting default profile should fail")
	}
}

func TestAppBrowserHistoryImportExportAndTaskPersistence(t *testing.T) {
	a := startCLIApp(t)
	tmpDir := t.TempDir()

	prof, err := a.CreateBrowserProfile("Portable History")
	if err != nil {
		t.Fatalf("CreateBrowserProfile: %v", err)
	}

	takeoutPath := filepath.Join(tmpDir, "BrowserHistory.json")
	takeoutPayload := map[string]any{
		"Browser History": []map[string]any{
			{
				"title":      "Takeout News",
				"url":        "https://news.example.com/top",
				"time_usec":  time.Now().Add(-2 * time.Hour).UnixMicro(),
				"page_transition": "LINK",
			},
			{
				"title":      "Takeout Docs",
				"url":        "https://docs.example.com/start",
				"time_usec":  time.Now().Add(-1 * time.Hour).UnixMicro(),
				"page_transition": "TYPED",
			},
		},
	}
	rawTakeout, _ := json.Marshal(takeoutPayload)
	if err := os.WriteFile(takeoutPath, rawTakeout, 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := a.ImportBrowserHistory(prof.ID, takeoutPath, "replace", true, false)
	if err != nil {
		t.Fatalf("ImportBrowserHistory (takeout): %v", err)
	}
	if res.Format != "takeout" || res.ImportedEntries != 2 || res.TotalEntries != 2 {
		t.Fatalf("unexpected takeout import result: %+v", res)
	}

	csvPath := filepath.Join(tmpDir, "extra.csv")
	csvContent := "url,title,visit_count,last_visit_at\nhttps://shop.example.com/item,Shop Item,4,2026-12-01T10:00:00Z\n"
	if err := os.WriteFile(csvPath, []byte(csvContent), 0o600); err != nil {
		t.Fatal(err)
	}
	csvRes, err := a.ImportBrowserHistory(prof.ID, csvPath, "merge", true, false)
	if err != nil {
		t.Fatalf("ImportBrowserHistory (csv merge): %v", err)
	}
	if csvRes.Format != "csv" || csvRes.TotalEntries != 3 {
		t.Fatalf("unexpected csv merge result: %+v", csvRes)
	}

	filtered, err := a.GetBrowserHistory(prof.ID, "shop.example.com", 50)
	if err != nil {
		t.Fatalf("GetBrowserHistory: %v", err)
	}
	if len(filtered.Entries) != 1 || filtered.Entries[0].Title != "Shop Item" {
		t.Fatalf("unexpected filtered history: %+v", filtered)
	}

	jsonExport := filepath.Join(tmpDir, "export.json")
	if _, err := a.ExportBrowserHistory(prof.ID, "json", jsonExport); err != nil {
		t.Fatalf("ExportBrowserHistory json: %v", err)
	}
	exportedBytes, err := os.ReadFile(jsonExport)
	if err != nil {
		t.Fatal(err)
	}
	var bundle models.BrowserHistoryBundle
	if err := json.Unmarshal(exportedBytes, &bundle); err != nil {
		t.Fatalf("unmarshal exported JSON: %v", err)
	}
	if len(bundle.History) != 3 {
		t.Fatalf("exported history count = %d, want 3", len(bundle.History))
	}

	zipExport := filepath.Join(tmpDir, "profile.zip")
	if _, err := a.ExportBrowserHistory(prof.ID, "zip", zipExport); err != nil {
		t.Fatalf("ExportBrowserHistory zip: %v", err)
	}
	targetProf, err := a.CreateBrowserProfile("Restored Profile")
	if err != nil {
		t.Fatal(err)
	}
	zipRes, err := a.ImportBrowserHistory(targetProf.ID, zipExport, "replace", true, true)
	if err != nil {
		t.Fatalf("ImportBrowserHistory zip: %v", err)
	}
	if !zipRes.AppliedFullProfile || zipRes.TotalEntries != 3 {
		t.Fatalf("unexpected zip import result: %+v", zipRes)
	}

	if err := a.DeleteBrowserHistoryEntry(prof.ID, "https://shop.example.com/item"); err != nil {
		t.Fatalf("DeleteBrowserHistoryEntry: %v", err)
	}
	afterDelete, err := a.GetBrowserHistory(prof.ID, "", 50)
	if err != nil || afterDelete.Total != 2 {
		t.Fatalf("afterDelete = %+v, err=%v", afterDelete, err)
	}
	if err := a.ClearBrowserHistory(prof.ID); err != nil {
		t.Fatalf("ClearBrowserHistory: %v", err)
	}
	afterClear, err := a.GetBrowserHistory(prof.ID, "", 50)
	if err != nil || afterClear.Total != 0 {
		t.Fatalf("afterClear = %+v, err=%v", afterClear, err)
	}

	// Verify Task, Batch, and Repeat persist BrowserProfileID + SkipHistorySeed
	createdTask, err := a.CreateTask(CreateTaskParams{
		Name:             "persisted-profile-task",
		URL:              "https://example.com",
		Steps:            []models.TaskStep{{Action: models.ActionNavigate, Value: "https://example.com"}},
		Priority:         5,
		IsolatedBrowser:  true,
		BrowserProfileID: targetProf.ID,
		SkipHistorySeed:  true,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	fetchedTask, err := a.GetTask(createdTask.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if fetchedTask.BrowserProfileID != targetProf.ID || !fetchedTask.SkipHistorySeed {
		t.Fatalf("task browser profile fields not persisted: %+v", fetchedTask)
	}

	batchGroup, err := a.CreateBatchWithOptions([]models.BatchTaskInput{
		{
			Name:             "batch-seed-override",
			URL:              "https://example.com",
			Steps:            []models.TaskStep{{Action: models.ActionNavigate, Value: "https://example.com"}},
			Priority:         5,
			IsolatedBrowser:  true,
			BrowserProfileID: targetProf.ID,
			SkipHistorySeed:  false,
		},
	}, false, false, true)
	if err != nil {
		t.Fatalf("CreateBatchWithOptions: %v", err)
	}
	batchTasks, err := a.ListTasksByBatch(batchGroup.ID)
	if err != nil || len(batchTasks) != 1 || batchTasks[0].BrowserProfileID != targetProf.ID {
		t.Fatalf("batchTasks = %+v, err=%v", batchTasks, err)
	}

	repGroup, err := a.CreateRepeatedTask(models.RepeatTaskInput{
		Name:             "repeat-{{n}}",
		URL:              "https://example.com/{{n}}",
		Steps:            []models.TaskStep{{Action: models.ActionNavigate, Value: "https://example.com/{{n}}"}},
		Repeat:           models.RepeatConfig{Mode: "counter", VarName: "n", StartVal: 1, EndVal: 1, Step: 1},
		Priority:         5,
		IsolatedProcess:  true,
		BrowserProfileID: targetProf.ID,
		SkipHistorySeed:  true,
		AutoStart:        false,
	})
	if err != nil {
		t.Fatalf("CreateRepeatedTask: %v", err)
	}
	repTasks, err := a.ListTasksByBatch(repGroup.ID)
	if err != nil || len(repTasks) != 1 || repTasks[0].BrowserProfileID != targetProf.ID || !repTasks[0].SkipHistorySeed {
		t.Fatalf("repTasks = %+v, err=%v", repTasks, err)
	}
}

func TestAppLaunchManualBrowserCapturesHistoryAndCookies(t *testing.T) {
	requireHeadedChrome(t)
	a := startCLIApp(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "fp_manual", Value: "session_ok", Path: "/"})
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><html><head><title>Manual Warmup Page</title></head><body><h1>Manual</h1></body></html>`)
	}))
	defer srv.Close()

	prof, err := a.CreateBrowserProfile("Manual Warmup")
	if err != nil {
		t.Fatal(err)
	}
	status, err := a.LaunchManualBrowser(models.ManualBrowserLaunchInput{
		ProfileID: prof.ID,
		StartURL:  srv.URL + "/warmup",
	})
	if err != nil {
		t.Fatalf("LaunchManualBrowser: %v", err)
	}
	if !status.Running || status.ProfileID != prof.ID || status.PID <= 0 {
		t.Fatalf("unexpected running manual status: %+v", status)
	}
	if err := a.DeleteBrowserProfile(prof.ID); err == nil {
		t.Fatal("deleting an open manual profile should fail")
	}

	time.Sleep(1500 * time.Millisecond)

	if err := a.StopManualBrowser(); err != nil {
		t.Fatalf("StopManualBrowser: %v", err)
	}
	stopped := a.GetManualBrowserStatus()
	if stopped.Running {
		t.Fatalf("expected stopped manual browser, got %+v", stopped)
	}

	hist, err := a.GetBrowserHistory(prof.ID, "warmup", 50)
	if err != nil {
		t.Fatalf("GetBrowserHistory: %v", err)
	}
	if len(hist.Entries) == 0 || !strings.Contains(hist.Entries[0].URL, "/warmup") {
		t.Fatalf("expected captured /warmup URL in history, got %+v", hist.Entries)
	}

	exportPath := filepath.Join(t.TempDir(), "captured.json")
	if _, err := a.ExportBrowserHistory(prof.ID, "json", exportPath); err != nil {
		t.Fatalf("ExportBrowserHistory: %v", err)
	}
	raw, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	var bundle models.BrowserHistoryBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		t.Fatal(err)
	}
	foundCookie := false
	for _, c := range bundle.Cookies {
		if c.Name == "fp_manual" && c.Value == "session_ok" {
			foundCookie = true
			break
		}
	}
	if !foundCookie {
		t.Fatalf("expected captured fp_manual cookie in bundle, got %+v", bundle.Cookies)
	}
}
