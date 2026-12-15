package browser

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"flowpilot/internal/models"
)

func TestProfileStoreCRUDAndHistoryImportExport(t *testing.T) {
	store, err := NewProfileStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewProfileStore: %v", err)
	}
	if store.DefaultProfileID() != "default" {
		t.Fatalf("default profile = %q, want default", store.DefaultProfileID())
	}

	custom, err := store.CreateProfile("research-1", "Research Profile")
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if custom.ID != "research-1" {
		t.Fatalf("unexpected id: %q", custom.ID)
	}
	if err := store.SetDefaultProfile("research-1"); err != nil {
		t.Fatalf("SetDefaultProfile: %v", err)
	}
	if store.DefaultProfileID() != "research-1" {
		t.Fatalf("default profile = %q, want research-1", store.DefaultProfileID())
	}
	if err := store.DeleteProfile("default", nil); err == nil {
		t.Fatal("expected error deleting built-in default profile")
	}

	takeout := []byte(`{"Browser History":[{"title":"First Site","url":"https://first.example.com/a","time_usec":1700000000000000}]}`)
	res, err := store.ImportFromBytes("research-1", "BrowserHistory.json", takeout, models.HistoryImportMerge, true, false, nil)
	if err != nil {
		t.Fatalf("Import takeout: %v", err)
	}
	if res.Format != "takeout" || res.ImportedEntries != 1 {
		t.Fatalf("unexpected takeout result: %+v", res)
	}

	csvData := []byte("url,title,visit_count,last_visit_at\nhttps://second.example.org/b,Second Page,3,2026-01-01T00:00:00Z\n")
	res2, err := store.ImportFromBytes("research-1", "history.csv", csvData, models.HistoryImportMerge, true, false, nil)
	if err != nil {
		t.Fatalf("Import csv: %v", err)
	}
	if res2.TotalEntries != 2 {
		t.Fatalf("expected 2 merged entries, got %d", res2.TotalEntries)
	}

	list, err := store.ReadHistory("research-1", "second", 50)
	if err != nil {
		t.Fatalf("ReadHistory search: %v", err)
	}
	if list.Total != 1 || list.Entries[0].URL != "https://second.example.org/b" {
		t.Fatalf("unexpected filtered history: %+v", list)
	}

	jsonOut := filepath.Join(t.TempDir(), "export.json")
	if _, err := store.ExportToFile("research-1", "json", jsonOut); err != nil {
		t.Fatalf("ExportToFile json: %v", err)
	}
	zipOut := filepath.Join(t.TempDir(), "profile.zip")
	if _, err := store.ExportToFile("research-1", "zip", zipOut); err != nil {
		t.Fatalf("ExportToFile zip: %v", err)
	}

	bundle := models.BrowserHistoryBundle{
		Version: "1.0",
		Format:  "flowpilot-browser-history",
		History: []models.BrowserHistoryEntry{{URL: "https://replaced.example.net", Title: "Replaced", VisitCount: 2}},
		Cookies: []models.BrowserCookieEntry{{Name: "sid", Value: "tok123", Domain: "replaced.example.net", Path: "/"}},
	}
	rawBundle, _ := json.Marshal(bundle)
	repRes, err := store.ImportFromBytes("default", "bundle.json", rawBundle, models.HistoryImportReplace, true, false, nil)
	if err != nil {
		t.Fatalf("Import replace bundle: %v", err)
	}
	if repRes.TotalEntries != 1 || repRes.ImportedCookies != 1 {
		t.Fatalf("unexpected replace result: %+v", repRes)
	}

	zipRes, err := store.ImportFromFile("default", zipOut, models.HistoryImportMerge, true, true, nil)
	if err != nil {
		t.Fatalf("Import ZIP merge: %v", err)
	}
	if !zipRes.AppliedFullProfile || zipRes.TotalEntries != 3 {
		t.Fatalf("expected merged zip total 3, got %+v", zipRes)
	}

	if err := store.DeleteHistoryEntry("default", "https://first.example.com/a", nil); err != nil {
		t.Fatalf("DeleteHistoryEntry: %v", err)
	}
	afterDel, err := store.ReadHistory("default", "", 50)
	if err != nil || afterDel.Total != 2 {
		t.Fatalf("expected 2 entries after delete, got %+v err=%v", afterDel, err)
	}

	if err := store.ClearHistory("default", nil); err != nil {
		t.Fatalf("ClearHistory: %v", err)
	}
	afterClear, err := store.ReadHistory("default", "", 50)
	if err != nil || afterClear.Total != 0 {
		t.Fatalf("expected 0 entries after clear, got %+v err=%v", afterClear, err)
	}
}

func TestProfileStoreRejectsZipSlipAndOpenManualLocks(t *testing.T) {
	store, err := NewProfileStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewProfileStore: %v", err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("../escape.txt")
	_, _ = w.Write([]byte("evil"))
	_ = zw.Close()

	if _, err := store.ImportFromBytes("default", "bad.zip", buf.Bytes(), models.HistoryImportReplace, true, true, nil); err == nil {
		t.Fatal("expected zip-slip error")
	}
	alwaysOpen := func(id string) bool { return id == "default" }
	if err := store.ClearHistory("default", alwaysOpen); err == nil {
		t.Fatal("expected error clearing open manual profile")
	}
}

func TestManualBrowserBuildsHistoryAndSeedsParallelIsolatedProcesses(t *testing.T) {
	requireChrome(t)
	if os.Getenv("DISPLAY") == "" {
		t.Skip("DISPLAY not set; headed test requires a display")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/verify" {
			gotCookie := ""
			if c, err := r.Cookie("fp_seed_cookie"); err == nil {
				gotCookie = c.Value
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, `<html><body><div id="cookie">%s</div><div id="ls"></div><script>document.getElementById('ls').textContent = localStorage.getItem('fp_seed_ls') || '';</script></body></html>`, gotCookie)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "manual_cookie", Value: "from_manual", Path: "/"})
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, `<html><head><title>Manual History Visit</title></head><body>Visited Manually</body></html>`)
	}))
	defer srv.Close()

	store, err := NewProfileStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewProfileStore: %v", err)
	}
	mgr := NewManualBrowserManager(store, nil)
	mgr.SetExtraAllocatorOptions(chromedp.Flag("no-sandbox", true), chromedp.Flag("disable-dev-shm-usage", true))

	manualCtx, manualCancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer manualCancel()
	status, err := mgr.Launch(manualCtx, models.ManualBrowserLaunchInput{
		ProfileID: "default",
		StartURL:  srv.URL + "/manual-page",
	})
	if err != nil {
		t.Fatalf("Manual Launch: %v", err)
	}
	if !status.Running || status.PID <= 0 {
		t.Fatalf("expected running manual Chrome with PID, got %+v", status)
	}
	time.Sleep(1500 * time.Millisecond)
	if err := mgr.Stop(); err != nil {
		t.Fatalf("Manual Stop: %v", err)
	}

	hist, err := store.ReadHistory("default", "", 20)
	if err != nil {
		t.Fatalf("ReadHistory after manual stop: %v", err)
	}
	foundManual := false
	for _, e := range hist.Entries {
		if strings.Contains(e.URL, "/manual-page") {
			foundManual = true
		}
	}
	if !foundManual {
		t.Fatalf("expected manual visit URL in default History DB, got %+v", hist.Entries)
	}

	// Also merge imported cookie + localStorage seed into default profile.
	importBundle := models.BrowserHistoryBundle{
		Version: "1.0",
		Format:  "flowpilot-browser-history",
		History: []models.BrowserHistoryEntry{{URL: "https://imported-seed.example.test/page", Title: "Imported Seed", VisitCount: 5}},
		Cookies: []models.BrowserCookieEntry{{Name: "fp_seed_cookie", Value: "cookie_ok", Domain: "127.0.0.1", Path: "/"}},
		LocalStorage: map[string]map[string]string{
			srv.URL: {"fp_seed_ls": "ls_ok"},
		},
	}
	rawImport, _ := json.Marshal(importBundle)
	if _, err := store.ImportFromBytes("default", "seed.json", rawImport, models.HistoryImportMerge, true, false, mgr.IsProfileOpen); err != nil {
		t.Fatalf("ImportFromBytes seed: %v", err)
	}

	runner, err := NewRunner(t.TempDir())
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	runner.SetHeadless(false)
	runner.SetAllowEval(true)
	runner.SetProcessPerTask(true)
	runner.SetProfileStore(store)
	base := NewBrowserPool(PoolConfig{Size: 2, MaxTabs: 1}, append(HeadedAllocatorOptions(), chromedp.Flag("no-sandbox", true), chromedp.Flag("disable-dev-shm-usage", true)))
	defer base.Stop()
	runner.SetPool(base)

	var wg sync.WaitGroup
	results := make([]*models.TaskResult, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			results[idx], errs[idx] = runner.RunTask(ctx, models.Task{
				ID:              fmt.Sprintf("seeded-iso-%d", idx),
				URL:             srv.URL + "/verify",
				IsolatedBrowser: true,
				Steps: []models.TaskStep{
					{Action: models.ActionNavigate, Value: srv.URL + "/verify"},
					{Action: models.ActionExtract, Selector: "#cookie", Value: "cookie"},
					{Action: models.ActionExtract, Selector: "#ls", Value: "ls"},
				},
			})
		}(i)
	}
	wg.Wait()
	for i := 0; i < 2; i++ {
		if errs[i] != nil {
			t.Fatalf("seeded task %d failed: %v", i, errs[i])
		}
		if results[i].ExtractedData["cookie"] != "cookie_ok" || results[i].ExtractedData["ls"] != "ls_ok" {
			t.Fatalf("task %d did not receive seeded state: %+v", i, results[i].ExtractedData)
		}
	}
}
