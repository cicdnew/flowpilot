package models

import "time"

type BrowserHistoryImportMode string

const (
	HistoryImportMerge   BrowserHistoryImportMode = "merge"
	HistoryImportReplace BrowserHistoryImportMode = "replace"
)

type BrowserHistoryEntry struct {
	URL         string    `json:"url"`
	Title       string    `json:"title,omitempty"`
	VisitCount  int       `json:"visitCount"`
	TypedCount  int       `json:"typedCount,omitempty"`
	LastVisitAt time.Time `json:"lastVisitAt"`
	Source      string    `json:"source,omitempty"`
}

type BrowserCookieEntry struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path,omitempty"`
	Expires  float64 `json:"expires,omitempty"`
	HTTPOnly bool    `json:"httpOnly,omitempty"`
	Secure   bool    `json:"secure,omitempty"`
	SameSite string  `json:"sameSite,omitempty"`
}

type BrowserHistoryBundle struct {
	Version        string                       `json:"version"`
	Format         string                       `json:"format"`
	ProfileID      string                       `json:"profileId,omitempty"`
	ProfileName    string                       `json:"profileName,omitempty"`
	ExportedAt     time.Time                    `json:"exportedAt"`
	History        []BrowserHistoryEntry        `json:"history"`
	Cookies        []BrowserCookieEntry         `json:"cookies,omitempty"`
	LocalStorage   map[string]map[string]string `json:"localStorage,omitempty"`
	SessionStorage map[string]map[string]string `json:"sessionStorage,omitempty"`
}

type BrowserProfile struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	IsDefault       bool      `json:"isDefault"`
	EntryCount      int       `json:"entryCount"`
	CookieCount     int       `json:"cookieCount"`
	SizeBytes       int64     `json:"sizeBytes"`
	HasHistory      bool      `json:"hasHistory"`
	HasCookies      bool      `json:"hasCookies"`
	HasStorage      bool      `json:"hasStorage"`
	HasFullSnapshot bool      `json:"hasFullSnapshot"`
	ManualOpen      bool      `json:"manualOpen"`
	ManualPID       int       `json:"manualPid,omitempty"`
	ManualURL       string    `json:"manualUrl,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type BrowserHistoryList struct {
	ProfileID   string                `json:"profileId"`
	ProfileName string                `json:"profileName"`
	Entries     []BrowserHistoryEntry `json:"entries"`
	Total       int                   `json:"total"`
}

type ManualBrowserLaunchInput struct {
	ProfileID string      `json:"profileId,omitempty"`
	StartURL  string      `json:"startUrl,omitempty"`
	Proxy     ProxyConfig `json:"proxy,omitempty"`
}

type ManualBrowserStatus struct {
	Running     bool       `json:"running"`
	ProfileID   string     `json:"profileId,omitempty"`
	ProfileName string     `json:"profileName,omitempty"`
	PID         int        `json:"pid,omitempty"`
	URL         string     `json:"url,omitempty"`
	ProxyServer string     `json:"proxyServer,omitempty"`
	StartedAt   *time.Time `json:"startedAt,omitempty"`
}

type BrowserProfileImportResult struct {
	ProfileID          string `json:"profileId"`
	Format             string `json:"format"`
	Mode               string `json:"mode"`
	ImportedEntries    int    `json:"importedEntries"`
	TotalEntries       int    `json:"totalEntries"`
	ImportedCookies    int    `json:"importedCookies"`
	AppliedFullProfile bool   `json:"appliedFullProfile"`
}
