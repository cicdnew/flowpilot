package main

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"flowpilot/internal/models"
)

type mcpProfileNameInput struct {
	Name string `json:"name" jsonschema:"display name for the new manual browser profile"`
}

type mcpProfileIDInput struct {
	ProfileID string `json:"profileId,omitempty" jsonschema:"browser profile id (defaults to active default profile)"`
}

type mcpBrowserSeedConfigInput struct {
	SeedIsolatedHistory   *bool  `json:"seedIsolatedHistory,omitempty" jsonschema:"seed manual/imported history + cookies + storage into isolated Chrome processes by default"`
	SeedFullProfile       *bool  `json:"seedFullProfile,omitempty" jsonschema:"clone full Chromium UserDataDir profile snapshot into isolated processes by default"`
	DefaultBrowserProfile string `json:"defaultBrowserProfile,omitempty" jsonschema:"profile id selected as default seed"`
}

type mcpLaunchManualBrowserInput struct {
	ProfileID string              `json:"profileId,omitempty" jsonschema:"profile id to open (defaults to default profile)"`
	StartURL  string              `json:"startUrl,omitempty" jsonschema:"optional URL to open on launch"`
	Proxy     *models.ProxyConfig `json:"proxy,omitempty" jsonschema:"optional proxy configuration"`
}

type mcpGetHistoryInput struct {
	ProfileID string `json:"profileId,omitempty" jsonschema:"profile id (defaults to active default profile)"`
	Search    string `json:"search,omitempty" jsonschema:"filter entries by URL or title substring"`
	Limit     int    `json:"limit,omitempty" jsonschema:"max entries to return (default 200)"`
}

type mcpDeleteHistoryEntryInput struct {
	ProfileID string `json:"profileId,omitempty" jsonschema:"profile id (defaults to active default profile)"`
	URL       string `json:"url" jsonschema:"exact URL to remove from history"`
}

type mcpExportHistoryInput struct {
	ProfileID  string `json:"profileId,omitempty" jsonschema:"profile id (defaults to active default profile)"`
	Format     string `json:"format,omitempty" jsonschema:"json (history+cookies+storage) or zip (full profile snapshot)"`
	OutputPath string `json:"outputPath,omitempty" jsonschema:"optional destination file path"`
}

type mcpImportHistoryInput struct {
	ProfileID        string `json:"profileId,omitempty" jsonschema:"profile id (defaults to active default profile)"`
	InputPath        string `json:"inputPath" jsonschema:"path to JSON, Chrome Takeout JSON, CSV, or profile ZIP"`
	Mode             string `json:"mode,omitempty" jsonschema:"merge (default) or replace"`
	ApplyHistory     *bool  `json:"applyHistory,omitempty" jsonschema:"import URL history entries (default true)"`
	ApplyFullProfile *bool  `json:"applyFullProfile,omitempty" jsonschema:"apply full Chromium UserDataDir snapshot from ZIP"`
}

func registerBrowserProfileTools(s *mcp.Server, a *App) {
	addMCPTool(s, "get_browser_seed_config", "Get isolated Chrome profile/history seeding defaults.", func(context.Context, mcpEmpty) (any, error) {
		return a.GetBrowserProfileSeedConfig(), nil
	})
	addMCPTool(s, "update_browser_seed_config", "Configure default manual/imported history and full-profile seeding for isolated Chrome processes.", func(_ context.Context, in mcpBrowserSeedConfigInput) (any, error) {
		cur := a.GetBrowserProfileSeedConfig()
		if in.SeedIsolatedHistory != nil {
			cur.SeedIsolatedHistory = *in.SeedIsolatedHistory
		}
		if in.SeedFullProfile != nil {
			cur.SeedFullProfile = *in.SeedFullProfile
		}
		if in.DefaultBrowserProfile != "" {
			cur.DefaultBrowserProfile = in.DefaultBrowserProfile
		}
		return a.UpdateBrowserProfileSeedConfig(cur)
	})
	addMCPTool(s, "list_browser_profiles", "List manual browser profiles with history counts, size, and active state.", func(context.Context, mcpEmpty) (any, error) {
		return a.ListBrowserProfiles()
	})
	addMCPTool(s, "create_browser_profile", "Create a new persistent manual browser profile.", func(_ context.Context, in mcpProfileNameInput) (any, error) {
		return a.CreateBrowserProfile(in.Name)
	})
	addMCPTool(s, "delete_browser_profile", "Delete a non-default manual browser profile.", func(_ context.Context, in mcpID) (any, error) {
		return "deleted", a.DeleteBrowserProfile(in.ID)
	})
	addMCPTool(s, "set_default_browser_profile", "Set which manual/imported browser profile seeds isolated processes by default.", func(_ context.Context, in mcpID) (any, error) {
		return "ok", a.SetDefaultBrowserProfile(in.ID)
	})
	addMCPTool(s, "launch_manual_browser", "Open a visible Chrome window bound to a persistent manual profile with optional URL and proxy.", func(_ context.Context, in mcpLaunchManualBrowserInput) (any, error) {
		req := models.ManualBrowserLaunchInput{ProfileID: in.ProfileID, StartURL: in.StartURL}
		if in.Proxy != nil {
			req.Proxy = *in.Proxy
		}
		return a.LaunchManualBrowser(req)
	})
	addMCPTool(s, "stop_manual_browser", "Close the manual browser session and flush Chrome History and cookies to disk.", func(context.Context, mcpEmpty) (any, error) {
		return "stopped", a.StopManualBrowser()
	})
	addMCPTool(s, "get_manual_browser_status", "Inspect whether a manual Chrome browser session is currently running.", func(context.Context, mcpEmpty) (any, error) {
		return a.GetManualBrowserStatus(), nil
	})
	addMCPTool(s, "get_browser_history", "Search and preview browsing history saved in a manual/imported profile.", func(_ context.Context, in mcpGetHistoryInput) (any, error) {
		return a.GetBrowserHistory(in.ProfileID, in.Search, in.Limit)
	})
	addMCPTool(s, "clear_browser_history", "Clear saved history and cookies from a profile.", func(_ context.Context, in mcpProfileIDInput) (any, error) {
		return "cleared", a.ClearBrowserHistory(in.ProfileID)
	})
	addMCPTool(s, "delete_browser_history_entry", "Remove a single URL from a profile's Chrome History database.", func(_ context.Context, in mcpDeleteHistoryEntryInput) (any, error) {
		return "deleted", a.DeleteBrowserHistoryEntry(in.ProfileID, in.URL)
	})
	addMCPTool(s, "export_browser_history", "Export browser history/cookies (json) or full Chromium profile snapshot (zip) to disk.", func(_ context.Context, in mcpExportHistoryInput) (any, error) {
		return a.ExportBrowserHistory(in.ProfileID, in.Format, in.OutputPath)
	})
	addMCPTool(s, "import_browser_history", "Import FlowPilot JSON, Chrome Takeout JSON, CSV, or profile ZIP into a profile (merge or replace).", func(_ context.Context, in mcpImportHistoryInput) (any, error) {
		applyHist := true
		if in.ApplyHistory != nil {
			applyHist = *in.ApplyHistory
		}
		applyFull := false
		if in.ApplyFullProfile != nil {
			applyFull = *in.ApplyFullProfile
		}
		return a.ImportBrowserHistory(in.ProfileID, in.InputPath, in.Mode, applyHist, applyFull)
	})
}
