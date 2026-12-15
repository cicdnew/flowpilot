package browser

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/tursodatabase/libsql-go"

	"flowpilot/internal/models"
	"flowpilot/internal/validation"
)

const (
	defaultProfileID          = "default"
	defaultProfileDisplayName = "Default Manual Profile"
	chromeEpochOffsetSec      = 11644473600
	historyBundleVersion      = "1.0"
	historyBundleFormat       = "flowpilot-browser-history"
	maxJSONImportBytes        = 50 * 1024 * 1024
	maxZIPImportBytes         = 512 * 1024 * 1024
)

type profileStoreState struct {
	DefaultProfileID string `json:"defaultProfileId"`
}

type profileMetadata struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	HasFullSnapshot bool      `json:"hasFullSnapshot"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type portableSeedData struct {
	Cookies        []models.BrowserCookieEntry         `json:"cookies,omitempty"`
	LocalStorage   map[string]map[string]string        `json:"localStorage,omitempty"`
	SessionStorage map[string]map[string]string        `json:"sessionStorage,omitempty"`
	Sources        map[string]string                   `json:"sources,omitempty"`
}

// ProfileSeedPayload holds portable cookies and web storage restored onto an isolated browser session.
type ProfileSeedPayload struct {
	ProfileID      string
	Cookies        []models.BrowserCookieEntry
	LocalStorage   map[string]map[string]string
	SessionStorage map[string]map[string]string
}

// ProfileStore persists manual Chrome profiles, Chromium History SQLite databases, and portable seeds.
type ProfileStore struct {
	mu      sync.RWMutex
	baseDir string
}

// NewProfileStore initializes profile storage under dataDir/browser_profiles and creates the default profile.
func NewProfileStore(dataDir string) (*ProfileStore, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("profile store data dir is required")
	}
	baseDir := filepath.Join(dataDir, "browser_profiles")
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return nil, fmt.Errorf("create browser_profiles dir: %w", err)
	}
	ps := &ProfileStore{baseDir: baseDir}
	if err := ps.ensureDefaultProfileLocked(); err != nil {
		return nil, err
	}
	return ps, nil
}

func (ps *ProfileStore) ensureDefaultProfileLocked() error {
	metaPath := filepath.Join(ps.baseDir, defaultProfileID, "profile.json")
	if _, err := os.Stat(metaPath); os.IsNotExist(err) {
		now := time.Now()
		if err := ps.initProfileDirLocked(defaultProfileID, defaultProfileDisplayName, now); err != nil {
			return err
		}
	}
	state, err := ps.readStateLocked()
	if err != nil || strings.TrimSpace(state.DefaultProfileID) == "" {
		return ps.writeStateLocked(profileStoreState{DefaultProfileID: defaultProfileID})
	}
	return nil
}

func (ps *ProfileStore) initProfileDirLocked(id, name string, now time.Time) error {
	pDir := filepath.Join(ps.baseDir, id)
	if err := os.MkdirAll(filepath.Join(pDir, "Default"), 0o700); err != nil {
		return fmt.Errorf("create profile directory %q: %w", id, err)
	}
	return ps.writeMetaLocked(profileMetadata{
		ID:        id,
		Name:      name,
		CreatedAt: now,
		UpdatedAt: now,
	})
}

func (ps *ProfileStore) statePath() string {
	return filepath.Join(ps.baseDir, "state.json")
}

func (ps *ProfileStore) readStateLocked() (profileStoreState, error) {
	raw, err := os.ReadFile(ps.statePath())
	if err != nil {
		return profileStoreState{}, err
	}
	var st profileStoreState
	if err := json.Unmarshal(raw, &st); err != nil {
		return profileStoreState{}, err
	}
	return st, nil
}

func (ps *ProfileStore) writeStateLocked(st profileStoreState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal profile state: %w", err)
	}
	return os.WriteFile(ps.statePath(), data, 0o600)
}

func (ps *ProfileStore) profileDirLocked(id string) string {
	return filepath.Join(ps.baseDir, id)
}

func (ps *ProfileStore) resolveProfileIDLocked(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed != "" {
		return trimmed
	}
	st, err := ps.readStateLocked()
	if err == nil && strings.TrimSpace(st.DefaultProfileID) != "" {
		return st.DefaultProfileID
	}
	return defaultProfileID
}

// DefaultProfileID returns the currently active default browser profile identifier.
func (ps *ProfileStore) DefaultProfileID() string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.resolveProfileIDLocked("")
}

// ProfileDir validates id and returns its profile directory path, creating the default profile if needed.
func (ps *ProfileStore) ProfileDir(id string) (string, error) {
	ps.mu.RLock()
	resolved := ps.resolveProfileIDLocked(id)
	ps.mu.RUnlock()
	if err := validation.ValidateBrowserProfileID(resolved); err != nil {
		return "", err
	}
	pDir := filepath.Join(ps.baseDir, resolved)
	if _, err := os.Stat(filepath.Join(pDir, "profile.json")); err != nil {
		return "", fmt.Errorf("browser profile %q not found", resolved)
	}
	return pDir, nil
}

func (ps *ProfileStore) readMetaLocked(id string) (profileMetadata, error) {
	raw, err := os.ReadFile(filepath.Join(ps.profileDirLocked(id), "profile.json"))
	if err != nil {
		return profileMetadata{}, fmt.Errorf("read profile %q metadata: %w", id, err)
	}
	var meta profileMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return profileMetadata{}, fmt.Errorf("decode profile %q metadata: %w", id, err)
	}
	return meta, nil
}

func (ps *ProfileStore) writeMetaLocked(meta profileMetadata) error {
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal profile metadata: %w", err)
	}
	return os.WriteFile(filepath.Join(ps.profileDirLocked(meta.ID), "profile.json"), raw, 0o600)
}

func (ps *ProfileStore) readSeedLocked(id string) portableSeedData {
	raw, err := os.ReadFile(filepath.Join(ps.profileDirLocked(id), "flowpilot_seed.json"))
	if err != nil {
		return portableSeedData{Sources: map[string]string{}}
	}
	var seed portableSeedData
	if err := json.Unmarshal(raw, &seed); err != nil {
		return portableSeedData{Sources: map[string]string{}}
	}
	if seed.Sources == nil {
		seed.Sources = map[string]string{}
	}
	return seed
}

func (ps *ProfileStore) writeSeedLocked(id string, seed portableSeedData) error {
	raw, err := json.MarshalIndent(seed, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal portable seed: %w", err)
	}
	return os.WriteFile(filepath.Join(ps.profileDirLocked(id), "flowpilot_seed.json"), raw, 0o600)
}

// CreateProfile creates a new persistent manual browser profile directory.
func (ps *ProfileStore) CreateProfile(id, name string) (models.BrowserProfile, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		trimmedID = slugifyProfileID(name)
	}
	if err := validation.ValidateBrowserProfileID(trimmedID); err != nil {
		return models.BrowserProfile{}, err
	}
	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = trimmedID
	}

	ps.mu.Lock()
	defer ps.mu.Unlock()
	if _, err := os.Stat(filepath.Join(ps.profileDirLocked(trimmedID), "profile.json")); err == nil {
		return models.BrowserProfile{}, fmt.Errorf("browser profile %q already exists", trimmedID)
	}
	if err := ps.initProfileDirLocked(trimmedID, displayName, time.Now()); err != nil {
		return models.BrowserProfile{}, err
	}
	return ps.buildProfileViewLocked(trimmedID, ps.resolveProfileIDLocked(""), nil)
}

func slugifyProfileID(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ' ':
			b.WriteRune('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return fmt.Sprintf("profile-%d", time.Now().Unix())
	}
	return out
}

// DeleteProfile deletes a non-default profile when no manual browser session holds it open.
func (ps *ProfileStore) DeleteProfile(id string, isOpen func(string) bool) error {
	trimmed := strings.TrimSpace(id)
	if err := validation.ValidateBrowserProfileID(trimmed); err != nil {
		return err
	}
	if trimmed == defaultProfileID {
		return fmt.Errorf("cannot delete built-in default profile")
	}
	if isOpen != nil && isOpen(trimmed) {
		return fmt.Errorf("stop manual browser for profile %q before deleting", trimmed)
	}

	ps.mu.Lock()
	defer ps.mu.Unlock()
	pDir := ps.profileDirLocked(trimmed)
	if _, err := os.Stat(filepath.Join(pDir, "profile.json")); err != nil {
		return fmt.Errorf("browser profile %q not found", trimmed)
	}
	if err := os.RemoveAll(pDir); err != nil {
		return fmt.Errorf("remove profile %q: %w", trimmed, err)
	}
	if ps.resolveProfileIDLocked("") == trimmed {
		return ps.writeStateLocked(profileStoreState{DefaultProfileID: defaultProfileID})
	}
	return nil
}

// SetDefaultProfile selects which profile seeds isolated tasks by default.
func (ps *ProfileStore) SetDefaultProfile(id string) error {
	trimmed := strings.TrimSpace(id)
	if err := validation.ValidateBrowserProfileID(trimmed); err != nil {
		return err
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if _, err := ps.readMetaLocked(trimmed); err != nil {
		return fmt.Errorf("browser profile %q not found", trimmed)
	}
	return ps.writeStateLocked(profileStoreState{DefaultProfileID: trimmed})
}

// ListProfiles lists all saved profiles with live history entry counts and manual browser status.
func (ps *ProfileStore) ListProfiles(manualStatus *models.ManualBrowserStatus) ([]models.BrowserProfile, error) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	entries, err := os.ReadDir(ps.baseDir)
	if err != nil {
		return nil, fmt.Errorf("read browser_profiles dir: %w", err)
	}
	defID := ps.resolveProfileIDLocked("")
	profiles := make([]models.BrowserProfile, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		prof, err := ps.buildProfileViewLocked(id, defID, manualStatus)
		if err != nil {
			continue
		}
		profiles = append(profiles, prof)
	}
	sort.Slice(profiles, func(i, j int) bool {
		if profiles[i].IsDefault != profiles[j].IsDefault {
			return profiles[i].IsDefault
		}
		return profiles[i].CreatedAt.Before(profiles[j].CreatedAt)
	})
	return profiles, nil
}

func (ps *ProfileStore) buildProfileViewLocked(id, defID string, manualStatus *models.ManualBrowserStatus) (models.BrowserProfile, error) {
	meta, err := ps.readMetaLocked(id)
	if err != nil {
		return models.BrowserProfile{}, err
	}
	pDir := ps.profileDirLocked(id)
	histEntries, _ := ps.readHistoryEntriesLocked(id)
	seed := ps.readSeedLocked(id)
	_, hasCookiesFile := statNonEmpty(filepath.Join(pDir, "Default", "Cookies"))
	_, hasStorageDir := statDirExists(filepath.Join(pDir, "Default", "Local Storage"))
	prof := models.BrowserProfile{
		ID:              meta.ID,
		Name:            meta.Name,
		IsDefault:       meta.ID == defID,
		EntryCount:      len(histEntries),
		CookieCount:     len(seed.Cookies),
		SizeBytes:       dirSizeBytes(pDir),
		HasHistory:      len(histEntries) > 0,
		HasCookies:      len(seed.Cookies) > 0 || hasCookiesFile,
		HasStorage:      len(seed.LocalStorage) > 0 || len(seed.SessionStorage) > 0 || hasStorageDir,
		HasFullSnapshot: meta.HasFullSnapshot || hasCookiesFile || hasStorageDir,
		CreatedAt:       meta.CreatedAt,
		UpdatedAt:       meta.UpdatedAt,
	}
	if manualStatus != nil && manualStatus.Running && manualStatus.ProfileID == id {
		prof.ManualOpen = true
		prof.ManualPID = manualStatus.PID
		prof.ManualURL = manualStatus.URL
	}
	return prof, nil
}

// ReadHistory returns filtered history entries sorted newest-first for preview in Settings or MCP.
func (ps *ProfileStore) ReadHistory(profileID, search string, limit int) (models.BrowserHistoryList, error) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	resolved := ps.resolveProfileIDLocked(profileID)
	meta, err := ps.readMetaLocked(resolved)
	if err != nil {
		return models.BrowserHistoryList{}, err
	}
	entries, err := ps.readHistoryEntriesLocked(resolved)
	if err != nil {
		return models.BrowserHistoryList{}, err
	}
	query := strings.ToLower(strings.TrimSpace(search))
	filtered := filterHistoryEntries(entries, query)
	total := len(filtered)
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return models.BrowserHistoryList{
		ProfileID:   meta.ID,
		ProfileName: meta.Name,
		Entries:     filtered,
		Total:       total,
	}, nil
}

func filterHistoryEntries(entries []models.BrowserHistoryEntry, query string) []models.BrowserHistoryEntry {
	if query == "" {
		return entries
	}
	out := make([]models.BrowserHistoryEntry, 0, len(entries))
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.URL), query) || strings.Contains(strings.ToLower(e.Title), query) {
			out = append(out, e)
		}
	}
	return out
}

func (ps *ProfileStore) readHistoryEntriesLocked(id string) ([]models.BrowserHistoryEntry, error) {
	histPath := filepath.Join(ps.profileDirLocked(id), "Default", "History")
	if _, err := os.Stat(histPath); err != nil {
		return []models.BrowserHistoryEntry{}, nil
	}
	tmpDir, err := os.MkdirTemp("", "fp-hist-read-*")
	if err != nil {
		return nil, fmt.Errorf("create history snapshot temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	snapPath := filepath.Join(tmpDir, "History")
	if err := copySQLiteWithSidecars(histPath, snapPath); err != nil {
		return nil, fmt.Errorf("snapshot History DB: %w", err)
	}
	db, err := sql.Open("libsql", "file:"+snapPath)
	if err != nil {
		return nil, fmt.Errorf("open History snapshot: %w", err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	rows, err := db.Query(`SELECT url, title, visit_count, typed_count, last_visit_time FROM urls ORDER BY last_visit_time DESC`)
	if err != nil {
		return []models.BrowserHistoryEntry{}, nil
	}
	defer rows.Close()

	seed := ps.readSeedLocked(id)
	out := make([]models.BrowserHistoryEntry, 0, 64)
	for rows.Next() {
		var u, title string
		var visits, typed int
		var lastUS int64
		if err := rows.Scan(&u, &title, &visits, &typed, &lastUS); err != nil {
			continue
		}
		if strings.TrimSpace(u) == "" {
			continue
		}
		src := seed.Sources[u]
		if src == "" {
			src = "manual"
		}
		out = append(out, models.BrowserHistoryEntry{
			URL:         u,
			Title:       title,
			VisitCount:  visits,
			TypedCount:  typed,
			LastVisitAt: fromChromeTime(lastUS),
			Source:      src,
		})
	}
	return out, nil
}

// ClearHistory clears browsing history entries and portable cookies/storage from the profile.
func (ps *ProfileStore) ClearHistory(profileID string, isOpen func(string) bool) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	resolved := ps.resolveProfileIDLocked(profileID)
	if isOpen != nil && isOpen(resolved) {
		return fmt.Errorf("stop manual browser for profile %q before clearing history", resolved)
	}
	meta, err := ps.readMetaLocked(resolved)
	if err != nil {
		return err
	}
	_ = removeHistoryFilesLocked(filepath.Join(ps.profileDirLocked(resolved), "Default", "History"))
	if err := ps.writeSeedLocked(resolved, portableSeedData{Sources: map[string]string{}}); err != nil {
		return err
	}
	meta.UpdatedAt = time.Now()
	return ps.writeMetaLocked(meta)
}

// DeleteHistoryEntry removes a single URL from the profile's Chrome History database.
func (ps *ProfileStore) DeleteHistoryEntry(profileID, targetURL string, isOpen func(string) bool) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	resolved := ps.resolveProfileIDLocked(profileID)
	if isOpen != nil && isOpen(resolved) {
		return fmt.Errorf("stop manual browser for profile %q before editing history", resolved)
	}
	meta, err := ps.readMetaLocked(resolved)
	if err != nil {
		return err
	}
	histPath := filepath.Join(ps.profileDirLocked(resolved), "Default", "History")
	if _, err := os.Stat(histPath); err != nil {
		return nil
	}
	db, err := openWritableHistoryDB(histPath)
	if err != nil {
		return err
	}
	defer db.Close()

	_, _ = db.Exec(`DELETE FROM visits WHERE url IN (SELECT id FROM urls WHERE url = ?)`, targetURL)
	if _, err := db.Exec(`DELETE FROM urls WHERE url = ?`, targetURL); err != nil {
		return fmt.Errorf("delete history url: %w", err)
	}
	seed := ps.readSeedLocked(resolved)
	delete(seed.Sources, targetURL)
	_ = ps.writeSeedLocked(resolved, seed)
	meta.UpdatedAt = time.Now()
	return ps.writeMetaLocked(meta)
}

// SavePortableCookies merges or updates captured browser cookies for portable JSON export/seeding.
func (ps *ProfileStore) SavePortableCookies(profileID string, cookies []models.BrowserCookieEntry) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	resolved := ps.resolveProfileIDLocked(profileID)
	meta, err := ps.readMetaLocked(resolved)
	if err != nil {
		return err
	}
	seed := ps.readSeedLocked(resolved)
	seed.Cookies = mergeCookieEntries(seed.Cookies, cookies)
	if err := ps.writeSeedLocked(resolved, seed); err != nil {
		return err
	}
	meta.UpdatedAt = time.Now()
	return ps.writeMetaLocked(meta)
}

// ExportBundle exports profile history and portable cookies/storage into a structured bundle.
func (ps *ProfileStore) ExportBundle(profileID string) (*models.BrowserHistoryBundle, error) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	resolved := ps.resolveProfileIDLocked(profileID)
	meta, err := ps.readMetaLocked(resolved)
	if err != nil {
		return nil, err
	}
	entries, err := ps.readHistoryEntriesLocked(resolved)
	if err != nil {
		return nil, err
	}
	seed := ps.readSeedLocked(resolved)
	return &models.BrowserHistoryBundle{
		Version:        historyBundleVersion,
		Format:         historyBundleFormat,
		ProfileID:      meta.ID,
		ProfileName:    meta.Name,
		ExportedAt:     time.Now().UTC(),
		History:        entries,
		Cookies:        seed.Cookies,
		LocalStorage:   seed.LocalStorage,
		SessionStorage: seed.SessionStorage,
	}, nil
}

// ExportToFile writes a profile as either portable JSON history+cookies+storage ("json") or full profile ("zip").
func (ps *ProfileStore) ExportToFile(profileID, format, outputPath string) (string, error) {
	cleaned := filepath.Clean(strings.TrimSpace(outputPath))
	if cleaned == "." || cleaned == "" {
		return "", fmt.Errorf("export output path is required")
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "json":
		bundle, err := ps.ExportBundle(profileID)
		if err != nil {
			return "", err
		}
		raw, err := json.MarshalIndent(bundle, "", "  ")
		if err != nil {
			return "", fmt.Errorf("marshal export bundle: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(cleaned), 0o700); err != nil {
			return "", fmt.Errorf("create export dir: %w", err)
		}
		if err := os.WriteFile(cleaned, raw, 0o600); err != nil {
			return "", fmt.Errorf("write export JSON: %w", err)
		}
		return cleaned, nil
	case "zip":
		ps.mu.RLock()
		defer ps.mu.RUnlock()
		resolved := ps.resolveProfileIDLocked(profileID)
		if _, err := ps.readMetaLocked(resolved); err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(cleaned), 0o700); err != nil {
			return "", fmt.Errorf("create export dir: %w", err)
		}
		if err := writeCleanProfileZIP(ps.profileDirLocked(resolved), cleaned); err != nil {
			return "", err
		}
		return cleaned, nil
	default:
		return "", fmt.Errorf("unsupported export format %q (use json or zip)", format)
	}
}

// ImportFromFile loads an exported JSON, Chrome Takeout JSON, CSV, or profile ZIP file into profileID.
func (ps *ProfileStore) ImportFromFile(profileID, inputPath string, mode models.BrowserHistoryImportMode, applyHistory, applyFullProfile bool, isOpen func(string) bool) (*models.BrowserProfileImportResult, error) {
	cleaned := filepath.Clean(strings.TrimSpace(inputPath))
	if cleaned == "" || cleaned == "." {
		return nil, fmt.Errorf("import file path is required")
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		return nil, fmt.Errorf("stat import file: %w", err)
	}
	if info.Size() > maxZIPImportBytes {
		return nil, fmt.Errorf("import file exceeds max %d bytes", maxZIPImportBytes)
	}
	raw, err := os.ReadFile(cleaned)
	if err != nil {
		return nil, fmt.Errorf("read import file: %w", err)
	}
	return ps.ImportFromBytes(profileID, filepath.Base(cleaned), raw, mode, applyHistory, applyFullProfile, isOpen)
}

// ImportFromBytes imports FlowPilot JSON, Chrome Takeout JSON, CSV, or profile ZIP payloads.
func (ps *ProfileStore) ImportFromBytes(profileID, filenameHint string, raw []byte, mode models.BrowserHistoryImportMode, applyHistory, applyFullProfile bool, isOpen func(string) bool) (*models.BrowserProfileImportResult, error) {
	if mode == "" {
		mode = models.HistoryImportMerge
	}
	if err := validation.ValidateHistoryImportMode(string(mode)); err != nil {
		return nil, err
	}
	if !applyHistory && !applyFullProfile {
		return nil, fmt.Errorf("enable at least one of applyHistory or applyFullProfile")
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()

	resolved := ps.resolveProfileIDLocked(profileID)
	if isOpen != nil && isOpen(resolved) {
		return nil, fmt.Errorf("stop manual browser for profile %q before importing", resolved)
	}
	meta, err := ps.readMetaLocked(resolved)
	if err != nil {
		return nil, err
	}

	if isZIPPayload(filenameHint, raw) {
		return ps.importZIPProfileLocked(meta, raw, mode, applyHistory, applyFullProfile)
	}
	if len(raw) > maxJSONImportBytes {
		return nil, fmt.Errorf("text history import exceeds %d bytes", maxJSONImportBytes)
	}
	bundle, detectedFmt, err := parseTextHistoryImport(filenameHint, raw)
	if err != nil {
		return nil, err
	}
	if !applyHistory {
		return &models.BrowserProfileImportResult{ProfileID: resolved, Format: detectedFmt, Mode: string(mode)}, nil
	}
	return ps.applyBundleImportLocked(meta, bundle, detectedFmt, mode)
}

func (ps *ProfileStore) importZIPProfileLocked(meta profileMetadata, raw []byte, mode models.BrowserHistoryImportMode, applyHistory, applyFullProfile bool) (*models.BrowserProfileImportResult, error) {
	existingHist, _ := ps.readHistoryEntriesLocked(meta.ID)
	existingSeed := ps.readSeedLocked(meta.ID)

	tmpDir, err := os.MkdirTemp("", "fp-zip-import-*")
	if err != nil {
		return nil, fmt.Errorf("create zip extract temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := extractSafeZIP(raw, tmpDir); err != nil {
		return nil, err
	}
	destDir := ps.profileDirLocked(meta.ID)
	if applyFullProfile {
		if mode == models.HistoryImportReplace {
			_ = clearProfileDataExceptMetaLocked(destDir)
		}
		if err := copyCleanProfileTree(tmpDir, destDir); err != nil {
			return nil, fmt.Errorf("apply imported full profile: %w", err)
		}
		meta.HasFullSnapshot = true
	} else if applyHistory {
		zipHist := filepath.Join(tmpDir, "Default", "History")
		if _, err := os.Stat(zipHist); err != nil {
			return nil, fmt.Errorf("profile zip missing Default/History")
		}
		destHist := filepath.Join(destDir, "Default", "History")
		if err := os.MkdirAll(filepath.Dir(destHist), 0o700); err != nil {
			return nil, err
		}
		if err := copySQLiteWithSidecars(zipHist, destHist); err != nil {
			return nil, err
		}
	}

	histEntries, _ := ps.readHistoryEntriesLocked(meta.ID)
	if applyHistory && mode == models.HistoryImportMerge {
		merged := mergeHistoryEntries(existingHist, histEntries)
		if err := ps.writeHistoryEntriesLocked(meta.ID, merged, models.HistoryImportReplace); err != nil {
			return nil, err
		}
		seed := ps.readSeedLocked(meta.ID)
		seed.Cookies = mergeCookieEntries(existingSeed.Cookies, seed.Cookies)
		_ = ps.writeSeedLocked(meta.ID, seed)
		histEntries = merged
	}
	meta.UpdatedAt = time.Now()
	if err := ps.writeMetaLocked(meta); err != nil {
		return nil, err
	}
	return &models.BrowserProfileImportResult{
		ProfileID:          meta.ID,
		Format:             "zip",
		Mode:               string(mode),
		ImportedEntries:    len(histEntries),
		TotalEntries:       len(histEntries),
		ImportedCookies:    len(ps.readSeedLocked(meta.ID).Cookies),
		AppliedFullProfile: applyFullProfile,
	}, nil
}

func (ps *ProfileStore) applyBundleImportLocked(meta profileMetadata, bundle *models.BrowserHistoryBundle, detectedFmt string, mode models.BrowserHistoryImportMode) (*models.BrowserProfileImportResult, error) {
	if err := ps.writeHistoryEntriesLocked(meta.ID, bundle.History, mode); err != nil {
		return nil, err
	}
	seed := ps.readSeedLocked(meta.ID)
	if mode == models.HistoryImportReplace {
		seed = portableSeedData{Sources: map[string]string{}}
	}
	for _, entry := range bundle.History {
		seed.Sources[entry.URL] = "imported"
	}
	seed.Cookies = mergeCookieEntries(seed.Cookies, bundle.Cookies)
	seed.LocalStorage = mergeOriginStorage(seed.LocalStorage, bundle.LocalStorage)
	seed.SessionStorage = mergeOriginStorage(seed.SessionStorage, bundle.SessionStorage)
	if err := ps.writeSeedLocked(meta.ID, seed); err != nil {
		return nil, err
	}
	totalEntries, _ := ps.readHistoryEntriesLocked(meta.ID)
	meta.UpdatedAt = time.Now()
	if err := ps.writeMetaLocked(meta); err != nil {
		return nil, err
	}
	return &models.BrowserProfileImportResult{
		ProfileID:       meta.ID,
		Format:          detectedFmt,
		Mode:            string(mode),
		ImportedEntries: len(bundle.History),
		TotalEntries:    len(totalEntries),
		ImportedCookies: len(bundle.Cookies),
	}, nil
}

func (ps *ProfileStore) writeHistoryEntriesLocked(id string, entries []models.BrowserHistoryEntry, mode models.BrowserHistoryImportMode) error {
	histPath := filepath.Join(ps.profileDirLocked(id), "Default", "History")
	if err := os.MkdirAll(filepath.Dir(histPath), 0o700); err != nil {
		return err
	}
	existing := []models.BrowserHistoryEntry{}
	if mode == models.HistoryImportMerge {
		existing, _ = ps.readHistoryEntriesLocked(id)
	}
	combined := entries
	if mode == models.HistoryImportMerge {
		combined = mergeHistoryEntries(existing, entries)
	}
	if mode == models.HistoryImportReplace {
		_ = removeHistoryFilesLocked(histPath)
	}

	db, err := openWritableHistoryDB(histPath)
	if err != nil {
		return err
	}
	defer db.Close()

	return populateChromeHistoryDB(db, combined)
}

// MaterializeSeed prepares an isolated temp Chromium user-data-dir for one task process safely.
func (ps *ProfileStore) MaterializeSeed(profileID, destUserDataDir string, includeHistory, includeFullProfile bool) (*ProfileSeedPayload, error) {
	if !includeHistory && !includeFullProfile {
		return nil, nil
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	resolved := ps.resolveProfileIDLocked(profileID)
	meta, err := ps.readMetaLocked(resolved)
	if err != nil {
		if resolved != defaultProfileID {
			return nil, err
		}
		return nil, nil
	}
	srcDir := ps.profileDirLocked(resolved)
	seed := ps.readSeedLocked(resolved)
	srcHist := filepath.Join(srcDir, "Default", "History")
	_, hasHist := statNonEmpty(srcHist)
	hasSeedData := len(seed.Cookies) > 0 || len(seed.LocalStorage) > 0 || len(seed.SessionStorage) > 0
	if !hasHist && !hasSeedData && (!includeFullProfile || !meta.HasFullSnapshot) {
		return nil, nil
	}

	destDefault := filepath.Join(destUserDataDir, "Default")
	if err := os.MkdirAll(destDefault, 0o700); err != nil {
		return nil, fmt.Errorf("create seed Default dir: %w", err)
	}
	if includeFullProfile {
		if err := copyCleanProfileTree(srcDir, destUserDataDir); err != nil {
			return nil, fmt.Errorf("clone full profile seed: %w", err)
		}
	} else if includeHistory && hasHist {
		if err := copySQLiteWithSidecars(srcHist, filepath.Join(destDefault, "History")); err != nil {
			return nil, fmt.Errorf("clone History DB seed: %w", err)
		}
	}

	return &ProfileSeedPayload{
		ProfileID:      resolved,
		Cookies:        append([]models.BrowserCookieEntry(nil), seed.Cookies...),
		LocalStorage:   cloneStorageMap(seed.LocalStorage),
		SessionStorage: cloneStorageMap(seed.SessionStorage),
	}, nil
}

func openWritableHistoryDB(histPath string) (*sql.DB, error) {
	db, err := sql.Open("libsql", "file:"+histPath)
	if err != nil {
		return nil, fmt.Errorf("open History sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := ensureChromeHistorySchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func ensureChromeHistorySchema(db *sql.DB) error {
	if rows, err := db.Query(`PRAGMA journal_mode=DELETE;`); err == nil {
		_ = rows.Close()
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS meta(key LONGVARCHAR NOT NULL UNIQUE PRIMARY KEY, value LONGVARCHAR);`,
		`CREATE TABLE IF NOT EXISTS urls(id INTEGER PRIMARY KEY AUTOINCREMENT,url LONGVARCHAR,title LONGVARCHAR,visit_count INTEGER DEFAULT 0 NOT NULL,typed_count INTEGER DEFAULT 0 NOT NULL,last_visit_time INTEGER NOT NULL,hidden INTEGER DEFAULT 0 NOT NULL);`,
		`CREATE TABLE IF NOT EXISTS visits(id INTEGER PRIMARY KEY AUTOINCREMENT,url INTEGER NOT NULL,visit_time INTEGER NOT NULL,from_visit INTEGER,external_referrer_url TEXT,transition INTEGER DEFAULT 0 NOT NULL,segment_id INTEGER,visit_duration INTEGER DEFAULT 0 NOT NULL,incremented_omnibox_typed_score BOOLEAN DEFAULT FALSE NOT NULL,opener_visit INTEGER,originator_cache_guid TEXT,originator_visit_id INTEGER,originator_from_visit INTEGER,originator_opener_visit INTEGER,is_known_to_sync BOOLEAN DEFAULT FALSE NOT NULL,consider_for_ntp_most_visited BOOLEAN DEFAULT FALSE NOT NULL,visited_link_id INTEGER DEFAULT 0 NOT NULL,app_id TEXT);`,
		`CREATE TABLE IF NOT EXISTS visit_source(id INTEGER PRIMARY KEY,source INTEGER NOT NULL);`,
		`CREATE TABLE IF NOT EXISTS keyword_search_terms (keyword_id INTEGER NOT NULL,url_id INTEGER NOT NULL,term LONGVARCHAR NOT NULL,normalized_term LONGVARCHAR NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS urls_url_index ON urls (url);`,
		`CREATE INDEX IF NOT EXISTS visits_url_index ON visits (url);`,
		`CREATE INDEX IF NOT EXISTS visits_time_index ON visits (visit_time);`,
		`INSERT OR IGNORE INTO meta(key, value) VALUES ('version', '70'), ('last_compatible_version', '16'), ('mmap_status', '-1');`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return fmt.Errorf("init History schema: %w", err)
		}
	}
	return nil
}

func populateChromeHistoryDB(db *sql.DB, entries []models.BrowserHistoryEntry) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM visits`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM urls`); err != nil {
		return err
	}
	for _, e := range entries {
		vc := e.VisitCount
		if vc <= 0 {
			vc = 1
		}
		lastUS := toChromeTime(e.LastVisitAt)
		res, err := tx.Exec(`INSERT INTO urls(url, title, visit_count, typed_count, last_visit_time, hidden) VALUES(?, ?, ?, ?, ?, 0)`,
			e.URL, e.Title, vc, e.TypedCount, lastUS)
		if err != nil {
			return fmt.Errorf("insert history url %q: %w", e.URL, err)
		}
		urlID, err := res.LastInsertId()
		if err == nil {
			_, _ = tx.Exec(`INSERT INTO visits(url, visit_time, from_visit, transition, segment_id) VALUES(?, ?, 0, 805306368, 0)`, urlID, lastUS)
		}
	}
	return tx.Commit()
}

func toChromeTime(t time.Time) int64 {
	if t.IsZero() {
		t = time.Now()
	}
	return t.UTC().Unix()*1_000_000 + int64(t.UTC().Nanosecond()/1000) + chromeEpochOffsetSec*1_000_000
}

func fromChromeTime(us int64) time.Time {
	unixMicro := us - chromeEpochOffsetSec*1_000_000
	if unixMicro <= 0 {
		return time.Time{}
	}
	return time.UnixMicro(unixMicro).UTC()
}

func parseTextHistoryImport(filenameHint string, raw []byte) (*models.BrowserHistoryBundle, string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, "", fmt.Errorf("import file is empty")
	}
	if trimmed[0] == '{' || trimmed[0] == '[' || strings.HasSuffix(strings.ToLower(filenameHint), ".json") {
		return parseJSONHistoryImport(trimmed)
	}
	return parseCSVHistoryImport(trimmed)
}

type takeoutWrapper struct {
	BrowserHistory []struct {
		Title    string `json:"title"`
		URL      string `json:"url"`
		TimeUSec int64  `json:"time_usec"`
	} `json:"Browser History"`
}

func parseJSONHistoryImport(raw []byte) (*models.BrowserHistoryBundle, string, error) {
	var takeout takeoutWrapper
	if err := json.Unmarshal(raw, &takeout); err == nil && len(takeout.BrowserHistory) > 0 {
		entries := make([]models.BrowserHistoryEntry, 0, len(takeout.BrowserHistory))
		for _, item := range takeout.BrowserHistory {
			if err := validation.ValidateHistoryURL(item.URL); err != nil {
				continue
			}
			ts := time.Now().UTC()
			if item.TimeUSec > 0 {
				ts = time.UnixMicro(item.TimeUSec).UTC()
			}
			entries = append(entries, models.BrowserHistoryEntry{
				URL:         item.URL,
				Title:       item.Title,
				VisitCount:  1,
				LastVisitAt: ts,
				Source:      "imported",
			})
		}
		return &models.BrowserHistoryBundle{Version: historyBundleVersion, Format: "takeout", History: normalizeHistoryEntries(entries)}, "takeout", nil
	}

	var bundle models.BrowserHistoryBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return nil, "", fmt.Errorf("parse history JSON: %w", err)
	}
	valid := make([]models.BrowserHistoryEntry, 0, len(bundle.History))
	for _, item := range bundle.History {
		if err := validation.ValidateHistoryURL(item.URL); err != nil {
			continue
		}
		item.Source = "imported"
		if item.VisitCount <= 0 {
			item.VisitCount = 1
		}
		if item.LastVisitAt.IsZero() {
			item.LastVisitAt = time.Now().UTC()
		}
		valid = append(valid, item)
	}
	bundle.History = normalizeHistoryEntries(valid)
	return &bundle, "json", nil
}

func parseCSVHistoryImport(raw []byte) (*models.BrowserHistoryBundle, string, error) {
	reader := csv.NewReader(bytes.NewReader(raw))
	records, err := reader.ReadAll()
	if err != nil {
		return nil, "", fmt.Errorf("parse history CSV: %w", err)
	}
	entries := make([]models.BrowserHistoryEntry, 0, len(records))
	for i, row := range records {
		if len(row) == 0 {
			continue
		}
		if i == 0 && strings.EqualFold(strings.TrimSpace(row[0]), "url") {
			continue
		}
		u := strings.TrimSpace(row[0])
		if err := validation.ValidateHistoryURL(u); err != nil {
			continue
		}
		title := ""
		if len(row) > 1 {
			title = strings.TrimSpace(row[1])
		}
		visits := 1
		if len(row) > 2 {
			if n, err := strconv.Atoi(strings.TrimSpace(row[2])); err == nil && n > 0 {
				visits = n
			}
		}
		ts := time.Now().UTC()
		if len(row) > 3 {
			if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(row[3])); err == nil {
				ts = parsed.UTC()
			}
		}
		entries = append(entries, models.BrowserHistoryEntry{
			URL:         u,
			Title:       title,
			VisitCount:  visits,
			LastVisitAt: ts,
			Source:      "imported",
		})
	}
	return &models.BrowserHistoryBundle{Version: historyBundleVersion, Format: "csv", History: normalizeHistoryEntries(entries)}, "csv", nil
}

func normalizeHistoryEntries(entries []models.BrowserHistoryEntry) []models.BrowserHistoryEntry {
	return mergeHistoryEntries(nil, entries)
}

func mergeHistoryEntries(base, incoming []models.BrowserHistoryEntry) []models.BrowserHistoryEntry {
	byURL := make(map[string]models.BrowserHistoryEntry, len(base)+len(incoming))
	upsert := func(e models.BrowserHistoryEntry) {
		if strings.TrimSpace(e.URL) == "" {
			return
		}
		if cur, exists := byURL[e.URL]; exists {
			cur.VisitCount += maxInt(e.VisitCount, 1)
			if e.TypedCount > cur.TypedCount {
				cur.TypedCount = e.TypedCount
			}
			if e.LastVisitAt.After(cur.LastVisitAt) {
				cur.LastVisitAt = e.LastVisitAt
				if e.Title != "" {
					cur.Title = e.Title
				}
			}
			if cur.Title == "" {
				cur.Title = e.Title
			}
			if e.Source == "manual" || cur.Source == "" {
				cur.Source = e.Source
			}
			byURL[e.URL] = cur
			return
		}
		if e.VisitCount <= 0 {
			e.VisitCount = 1
		}
		if e.LastVisitAt.IsZero() {
			e.LastVisitAt = time.Now().UTC()
		}
		byURL[e.URL] = e
	}
	for _, e := range base {
		upsert(e)
	}
	for _, e := range incoming {
		upsert(e)
	}
	out := make([]models.BrowserHistoryEntry, 0, len(byURL))
	for _, e := range byURL {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].LastVisitAt.After(out[j].LastVisitAt)
	})
	return out
}

func mergeCookieEntries(base, incoming []models.BrowserCookieEntry) []models.BrowserCookieEntry {
	byKey := make(map[string]models.BrowserCookieEntry, len(base)+len(incoming))
	key := func(c models.BrowserCookieEntry) string {
		p := c.Path
		if p == "" {
			p = "/"
		}
		return c.Domain + "|" + p + "|" + c.Name
	}
	for _, c := range base {
		if c.Name != "" && c.Domain != "" {
			byKey[key(c)] = c
		}
	}
	for _, c := range incoming {
		if c.Name != "" && c.Domain != "" {
			byKey[key(c)] = c
		}
	}
	out := make([]models.BrowserCookieEntry, 0, len(byKey))
	for _, c := range byKey {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Domain != out[j].Domain {
			return out[i].Domain < out[j].Domain
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func mergeOriginStorage(base, incoming map[string]map[string]string) map[string]map[string]string {
	if len(base) == 0 && len(incoming) == 0 {
		return nil
	}
	out := cloneStorageMap(base)
	if out == nil {
		out = make(map[string]map[string]string)
	}
	for origin, kv := range incoming {
		if origin == "" {
			continue
		}
		if out[origin] == nil {
			out[origin] = make(map[string]string, len(kv))
		}
		for k, v := range kv {
			out[origin][k] = v
		}
	}
	return out
}

func cloneStorageMap(in map[string]map[string]string) map[string]map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]map[string]string, len(in))
	for origin, kv := range in {
		cp := make(map[string]string, len(kv))
		for k, v := range kv {
			cp[k] = v
		}
		out[origin] = cp
	}
	return out
}

func isZIPPayload(filenameHint string, raw []byte) bool {
	if len(raw) >= 4 && raw[0] == 'P' && raw[1] == 'K' && raw[2] == 3 && raw[3] == 4 {
		return true
	}
	return strings.HasSuffix(strings.ToLower(filenameHint), ".zip")
}

func isTransientProfileEntry(relPath string) bool {
	slash := filepath.ToSlash(relPath)
	base := filepath.Base(slash)
	switch base {
	case "SingletonLock", "SingletonCookie", "SingletonSocket", "LOCK", "LOG", "LOG.old", "profile.json":
		return true
	}
	if strings.HasSuffix(base, "-journal") || strings.HasSuffix(base, "-wal") || strings.HasSuffix(base, "-shm") {
		return true
	}
	for _, seg := range strings.Split(slash, "/") {
		switch seg {
		case "Cache", "Code Cache", "GPUCache", "DawnGraphiteCache", "DawnWebGPUCache", "ShaderCache", "GrShaderCache":
			return true
		}
	}
	return false
}

func copySQLiteWithSidecars(srcDB, destDB string) error {
	if err := os.MkdirAll(filepath.Dir(destDB), 0o700); err != nil {
		return err
	}
	return copyRegularFile(srcDB, destDB)
}

func copyRegularFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func copyCleanProfileTree(srcRoot, dstRoot string) error {
	return filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil || rel == "." {
			return err
		}
		if isTransientProfileEntry(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		target := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return copyRegularFile(path, target)
	})
}

func writeCleanProfileZIP(srcRoot, outZIP string) error {
	f, err := os.OpenFile(outZIP, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create zip file: %w", err)
	}
	zw := zip.NewWriter(f)
	walkErr := filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil || rel == "." {
			return err
		}
		if isTransientProfileEntry(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(w, in)
		return err
	})
	closeZipErr := zw.Close()
	closeFileErr := f.Close()
	if walkErr != nil {
		return fmt.Errorf("archive profile tree: %w", walkErr)
	}
	if closeZipErr != nil {
		return closeZipErr
	}
	return closeFileErr
}

func extractSafeZIP(raw []byte, dstDir string) error {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return fmt.Errorf("invalid zip archive: %w", err)
	}
	var totalWritten int64
	cleanBase := filepath.Clean(dstDir) + string(os.PathSeparator)
	for _, zf := range zr.File {
		rel := filepath.Clean(zf.Name)
		if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return fmt.Errorf("zip entry escapes target dir: %q", zf.Name)
		}
		if isTransientProfileEntry(rel) || zf.FileInfo().IsDir() {
			continue
		}
		target := filepath.Join(dstDir, rel)
		if !strings.HasPrefix(target, cleanBase) {
			return fmt.Errorf("zip entry escapes target dir: %q", zf.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		n, err := extractZipEntryFile(zf, target, maxZIPImportBytes-totalWritten)
		if err != nil {
			return err
		}
		totalWritten += n
	}
	return nil
}

func extractZipEntryFile(zf *zip.File, target string, remainingBudget int64) (int64, error) {
	rc, err := zf.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()

	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(rc, remainingBudget+1))
	closeErr := out.Close()
	if err != nil {
		return 0, err
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if n > remainingBudget {
		return 0, fmt.Errorf("zip uncompressed contents exceed %d bytes", maxZIPImportBytes)
	}
	return n, nil
}

func clearProfileDataExceptMetaLocked(pDir string) error {
	entries, err := os.ReadDir(pDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == "profile.json" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(pDir, e.Name())); err != nil {
			return err
		}
	}
	return os.MkdirAll(filepath.Join(pDir, "Default"), 0o700)
}

func removeHistoryFilesLocked(histPath string) error {
	for _, p := range []string{histPath, histPath + "-journal", histPath + "-wal", histPath + "-shm"} {
		_ = os.Remove(p)
	}
	return nil
}

func statNonEmpty(path string) (int64, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return 0, false
	}
	return info.Size(), true
}

func statDirExists(path string) (int64, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return 0, false
	}
	return 0, true
}

func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
