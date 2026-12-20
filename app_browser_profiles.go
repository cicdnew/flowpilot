package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"flowpilot/internal/browser"
	"flowpilot/internal/models"
)

var saveFileDialog = wailsRuntime.SaveFileDialog

type BrowserProfileSeedConfig struct {
	SeedIsolatedHistory   bool   `json:"seedIsolatedHistory"`
	SeedFullProfile       bool   `json:"seedFullProfile"`
	DefaultBrowserProfile string `json:"defaultBrowserProfile"`
}

func (a *App) browserProfileStoreReady() (*browser.ProfileStore, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	if a.profileStore == nil {
		return nil, fmt.Errorf("browser profile store not initialized")
	}
	return a.profileStore, nil
}

func (a *App) saveConfigSnapshot(fullCopy AppConfig, configPath string) {
	if configPath == "" {
		return
	}
	raw, err := json.MarshalIndent(fullCopy, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(configPath, raw, 0o600); err != nil {
		return
	}
	if info, statErr := os.Stat(configPath); statErr == nil {
		a.configMu.Lock()
		a.configModTime = info.ModTime()
		a.configMu.Unlock()
	}
}

func (a *App) GetBrowserProfileSeedConfig() BrowserProfileSeedConfig {
	a.configMu.Lock()
	defer a.configMu.Unlock()
	defID := a.config.DefaultBrowserProfile
	if defID == "" && a.profileStore != nil {
		defID = a.profileStore.DefaultProfileID()
	}
	if defID == "" {
		defID = "default"
	}
	return BrowserProfileSeedConfig{
		SeedIsolatedHistory:   a.config.SeedIsolatedHistory,
		SeedFullProfile:       a.config.SeedFullProfile,
		DefaultBrowserProfile: defID,
	}
}

func (a *App) UpdateBrowserProfileSeedConfig(cfg BrowserProfileSeedConfig) (BrowserProfileSeedConfig, error) {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return BrowserProfileSeedConfig{}, err
	}
	defID := strings.TrimSpace(cfg.DefaultBrowserProfile)
	if defID != "" {
		if err := store.SetDefaultProfile(defID); err != nil {
			return BrowserProfileSeedConfig{}, err
		}
	} else {
		defID = store.DefaultProfileID()
	}

	a.configMu.Lock()
	a.config.SeedIsolatedHistory = cfg.SeedIsolatedHistory
	a.config.SeedFullProfile = cfg.SeedFullProfile
	a.config.DefaultBrowserProfile = defID
	configPath := a.configPath
	fullCopy := a.config
	a.configMu.Unlock()

	if a.runner != nil {
		a.runner.SetSeedConfig(cfg.SeedIsolatedHistory, cfg.SeedFullProfile)
	}
	a.saveConfigSnapshot(fullCopy, configPath)
	return a.GetBrowserProfileSeedConfig(), nil
}

func (a *App) ListBrowserProfiles() ([]models.BrowserProfile, error) {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return nil, err
	}
	var st models.ManualBrowserStatus
	if a.manualBrowser != nil {
		st = a.manualBrowser.Status()
	}
	return store.ListProfiles(&st)
}

func (a *App) CreateBrowserProfile(name string) (models.BrowserProfile, error) {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return models.BrowserProfile{}, err
	}
	return store.CreateProfile("", name)
}

func (a *App) DeleteBrowserProfile(id string) error {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return err
	}
	return store.DeleteProfile(id, a.isManualProfileOpen)
}

func (a *App) SetDefaultBrowserProfile(id string) error {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return err
	}
	if err := store.SetDefaultProfile(id); err != nil {
		return err
	}
	a.configMu.Lock()
	a.config.DefaultBrowserProfile = strings.TrimSpace(id)
	configPath := a.configPath
	fullCopy := a.config
	a.configMu.Unlock()
	a.saveConfigSnapshot(fullCopy, configPath)
	return nil
}

func (a *App) LaunchManualBrowser(input models.ManualBrowserLaunchInput) (models.ManualBrowserStatus, error) {
	if _, err := a.browserProfileStoreReady(); err != nil {
		return models.ManualBrowserStatus{}, err
	}
	if a.manualBrowser == nil {
		return models.ManualBrowserStatus{}, fmt.Errorf("manual browser manager not initialized")
	}
	return a.manualBrowser.Launch(a.ctx, input)
}

func (a *App) StopManualBrowser() error {
	if err := a.ready(); err != nil {
		return err
	}
	if a.manualBrowser == nil {
		return nil
	}
	return a.manualBrowser.Stop()
}

func (a *App) GetManualBrowserStatus() models.ManualBrowserStatus {
	if a.manualBrowser == nil {
		return models.ManualBrowserStatus{}
	}
	return a.manualBrowser.Status()
}

func (a *App) GetBrowserHistory(profileID, search string, limit int) (models.BrowserHistoryList, error) {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return models.BrowserHistoryList{}, err
	}
	if limit <= 0 {
		limit = 200
	}
	return store.ReadHistory(profileID, search, limit)
}

func (a *App) ClearBrowserHistory(profileID string) error {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return err
	}
	return store.ClearHistory(profileID, a.isManualProfileOpen)
}

func (a *App) DeleteBrowserHistoryEntry(profileID, url string) error {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return err
	}
	return store.DeleteHistoryEntry(profileID, url, a.isManualProfileOpen)
}

func (a *App) ExportBrowserHistory(profileID, format, outputPath string) (string, error) {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(outputPath) == "" {
		ext := "json"
		if strings.EqualFold(strings.TrimSpace(format), "zip") {
			ext = "zip"
		}
		targetID := strings.TrimSpace(profileID)
		if targetID == "" {
			targetID = store.DefaultProfileID()
		}
		outputPath = filepath.Join(a.dataDir, fmt.Sprintf("browser_history_%s_%d.%s", browser.SanitizeFilename(targetID), time.Now().Unix(), ext))
	}
	return store.ExportToFile(profileID, format, outputPath)
}

func (a *App) ExportBrowserHistoryDialog(profileID, format string) (string, error) {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return "", err
	}
	targetID := strings.TrimSpace(profileID)
	if targetID == "" {
		targetID = store.DefaultProfileID()
	}
	isZIP := strings.EqualFold(strings.TrimSpace(format), "zip")
	defaultName := fmt.Sprintf("flowpilot-history-%s.json", browser.SanitizeFilename(targetID))
	filters := []wailsRuntime.FileFilter{{DisplayName: "FlowPilot History (*.json)", Pattern: "*.json"}}
	if isZIP {
		defaultName = fmt.Sprintf("flowpilot-profile-%s.zip", browser.SanitizeFilename(targetID))
		filters = []wailsRuntime.FileFilter{{DisplayName: "Chromium Profile Snapshot (*.zip)", Pattern: "*.zip"}}
	}
	chosen, err := saveFileDialog(a.ctx, wailsRuntime.SaveDialogOptions{
		Title:           "Export Browser History",
		DefaultFilename: defaultName,
		Filters:         filters,
	})
	if err != nil {
		return "", fmt.Errorf("save file dialog: %w", err)
	}
	if chosen == "" {
		return "", nil
	}
	return store.ExportToFile(targetID, format, chosen)
}

func (a *App) ImportBrowserHistory(profileID, inputPath, mode string, applyHistory, applyFullProfile bool) (*models.BrowserProfileImportResult, error) {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return nil, err
	}
	return store.ImportFromFile(profileID, inputPath, models.BrowserHistoryImportMode(mode), applyHistory, applyFullProfile, a.isManualProfileOpen)
}

func (a *App) ImportBrowserHistoryDialog(profileID, mode string, applyHistory, applyFullProfile bool) (*models.BrowserProfileImportResult, error) {
	store, err := a.browserProfileStoreReady()
	if err != nil {
		return nil, err
	}
	chosen, err := openFileDialog(a.ctx, wailsRuntime.OpenDialogOptions{
		Title: "Import Browser History or Profile",
		Filters: []wailsRuntime.FileFilter{
			{DisplayName: "History & Profile (*.json, *.zip, *.csv)", Pattern: "*.json;*.zip;*.csv"},
			{DisplayName: "All Files (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("open file dialog: %w", err)
	}
	if chosen == "" {
		return &models.BrowserProfileImportResult{}, nil
	}
	return store.ImportFromFile(profileID, chosen, models.BrowserHistoryImportMode(mode), applyHistory, applyFullProfile, a.isManualProfileOpen)
}

func (a *App) isManualProfileOpen(profileID string) bool {
	if a.manualBrowser == nil {
		return false
	}
	return a.manualBrowser.IsProfileOpen(profileID)
}
