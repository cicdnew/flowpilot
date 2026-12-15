package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"flowpilot/internal/models"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpBatchInput struct {
	Tasks              []mcpTaskInput `json:"tasks" jsonschema:"tasks to create as one batch"`
	AutoStart          bool           `json:"autoStart,omitempty" jsonschema:"queue every task immediately"`
	UniqueProxyPerTask bool           `json:"uniqueProxyPerTask,omitempty" jsonschema:"assign 1 unique active proxy per Chromium process"`
	IsolatedProcess    bool           `json:"isolatedProcess,omitempty" jsonschema:"launch 1 isolated Chromium OS process per task"`
}

type mcpRunBatchInput struct {
	Tasks              []mcpTaskInput `json:"tasks" jsonschema:"tasks to create, run in parallel, and wait for"`
	UniqueProxyPerTask bool           `json:"uniqueProxyPerTask,omitempty" jsonschema:"assign 1 unique active proxy per Chromium process"`
	IsolatedProcess    bool           `json:"isolatedProcess,omitempty" jsonschema:"launch 1 isolated Chromium OS process per task"`
	WaitTimeoutSec     int            `json:"waitTimeoutSec,omitempty" jsonschema:"seconds to wait for all batch tasks (default 300, max 3600)"`
}

type mcpBatchWaitResult struct {
	Finished           bool                 `json:"finished"`
	BatchID            string               `json:"batchId"`
	Batch              *models.BatchGroup   `json:"batch,omitempty"`
	Progress           models.BatchProgress `json:"progress"`
	Tasks              []models.Task        `json:"tasks"`
	DistinctProxies    int                  `json:"distinctProxies"`
	DistinctBrowserPIDs int                 `json:"distinctBrowserPids"`
}

type mcpBatchFromFlowInput struct {
	FlowID             string               `json:"flowId" jsonschema:"recorded flow id"`
	URLs               []string             `json:"urls" jsonschema:"one task is created per URL"`
	NamingTemplate     string               `json:"namingTemplate,omitempty" jsonschema:"e.g. {{index}} - {{domain}}"`
	Priority           int                  `json:"priority,omitempty"`
	Tags               []string             `json:"tags,omitempty"`
	AutoStart          bool                 `json:"autoStart,omitempty"`
	Timeout            int                  `json:"timeout,omitempty"`
	Proxy              *models.ProxyConfig  `json:"proxy,omitempty" jsonschema:"optional base proxy config or routing settings"`
	Proxies            []models.ProxyConfig `json:"proxies,omitempty" jsonschema:"optional per-task proxy list matching urls order"`
	ProxyCountry       string               `json:"proxyCountry,omitempty" jsonschema:"ISO country code to pull unique proxies from"`
	ProxyFallback      string               `json:"proxyFallback,omitempty" jsonschema:"strict, any_healthy, or direct"`
	UniqueProxyPerTask bool                 `json:"uniqueProxyPerTask,omitempty" jsonschema:"assign 1 unique active proxy per Chromium process"`
	IsolatedProcess    bool                 `json:"isolatedProcess,omitempty" jsonschema:"launch 1 isolated Chromium OS process per task"`
	BrowserProfileID   string               `json:"browserProfileId,omitempty" jsonschema:"override browser profile id for history/profile seeding"`
	SkipHistorySeed    bool                 `json:"skipHistorySeed,omitempty" jsonschema:"run with clean fresh Chrome profiles instead of default history seeding"`
}

type mcpRunBatchFromFlowInput struct {
	mcpBatchFromFlowInput
	WaitTimeoutSec int `json:"waitTimeoutSec,omitempty" jsonschema:"seconds to wait for all batch tasks (default 300, max 3600)"`
}

type mcpRepeatTaskInput struct {
	Name               string                    `json:"name" jsonschema:"task name template supporting {{varName}} and {{index}}"`
	URL                string                    `json:"url" jsonschema:"URL template supporting {{varName}} and {{index}}"`
	Steps              []models.TaskStep         `json:"steps" jsonschema:"task steps"`
	Repeat             models.RepeatConfig       `json:"repeat" jsonschema:"repeat mode configuration"`
	Proxy              *models.ProxyConfig       `json:"proxy,omitempty" jsonschema:"optional proxy config"`
	UniqueProxyPerTask bool                      `json:"uniqueProxyPerTask,omitempty" jsonschema:"assign 1 unique active proxy per Chromium process"`
	IsolatedProcess    bool                      `json:"isolatedProcess,omitempty" jsonschema:"launch 1 isolated Chromium OS process per task"`
	BrowserProfileID   string                    `json:"browserProfileId,omitempty" jsonschema:"override browser profile id for history/profile seeding"`
	SkipHistorySeed    bool                      `json:"skipHistorySeed,omitempty" jsonschema:"run with clean fresh Chrome profiles instead of default history seeding"`
	Priority           int                       `json:"priority,omitempty"`
	AutoStart          bool                      `json:"autoStart,omitempty"`
	Tags               []string                  `json:"tags,omitempty"`
	Timeout            int                       `json:"timeout,omitempty"`
	LoggingPolicy      *models.TaskLoggingPolicy `json:"loggingPolicy,omitempty"`
}

type mcpFlowTaskInput struct {
	FlowID          string              `json:"flowId" jsonschema:"recorded flow id"`
	Name            string              `json:"name,omitempty"`
	URL             string              `json:"url,omitempty" jsonschema:"override start URL"`
	Priority        int                 `json:"priority,omitempty"`
	Tags            []string            `json:"tags,omitempty"`
	AutoStart       bool                `json:"autoStart,omitempty"`
	Proxy            *models.ProxyConfig `json:"proxy,omitempty" jsonschema:"optional proxy configuration"`
	IsolatedBrowser  bool                `json:"isolatedBrowser,omitempty" jsonschema:"launch an isolated Chromium process"`
	BrowserProfileID string              `json:"browserProfileId,omitempty" jsonschema:"override browser profile id for history/profile seeding"`
	SkipHistorySeed  bool                `json:"skipHistorySeed,omitempty" jsonschema:"skip default history/profile seeding"`
}

type mcpPlayFlowInput struct {
	FlowID           string              `json:"flowId" jsonschema:"recorded flow id"`
	URL              string              `json:"url,omitempty" jsonschema:"override start URL"`
	Timeout          int                 `json:"timeout,omitempty"`
	Proxy            *models.ProxyConfig `json:"proxy,omitempty" jsonschema:"optional proxy configuration"`
	IsolatedBrowser  bool                `json:"isolatedBrowser,omitempty" jsonschema:"launch an isolated Chromium process"`
	BrowserProfileID string              `json:"browserProfileId,omitempty" jsonschema:"override browser profile id for history/profile seeding"`
	SkipHistorySeed  bool                `json:"skipHistorySeed,omitempty" jsonschema:"skip default history/profile seeding"`
}

type mcpPathInput struct {
	Path string `json:"path" jsonschema:"absolute path to an exported flow or task JSON file"`
}

type mcpScheduleInput struct {
	Name     string   `json:"name"`
	CronExpr string   `json:"cronExpr" jsonschema:"5-field cron expression, e.g. */15 * * * *"`
	FlowID   string   `json:"flowId" jsonschema:"recorded flow to run"`
	URL      string   `json:"url,omitempty"`
	Priority int      `json:"priority,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

type mcpToggleInput struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

type mcpProxyInput struct {
	Server               string `json:"server" jsonschema:"host:port"`
	Protocol             string `json:"protocol,omitempty" jsonschema:"http, https or socks5 (default http)"`
	Username             string `json:"username,omitempty"`
	Password             string `json:"password,omitempty"`
	Geo                  string `json:"geo,omitempty" jsonschema:"ISO country code"`
	MaxRequestsPerMinute int    `json:"maxRequestsPerMinute,omitempty"`
}

type mcpBulkProxiesInput struct {
	Proxies []BulkProxyInput `json:"proxies" jsonschema:"list of proxies to import into the pool"`
}

type mcpProxyPresetInput struct {
	Name            string `json:"name" jsonschema:"preset display name"`
	Country         string `json:"country,omitempty" jsonschema:"ISO country code"`
	Fallback        string `json:"fallback,omitempty" jsonschema:"strict, any_healthy, or direct"`
	RandomByCountry bool   `json:"randomByCountry,omitempty"`
}

type mcpLogsInput struct {
	TaskID  string `json:"taskId,omitempty" jsonschema:"only logs for this task"`
	BatchID string `json:"batchId,omitempty" jsonschema:"only logs for this batch"`
	Level   string `json:"level,omitempty" jsonschema:"debug, info, warning or error"`
	Limit   int    `json:"limit,omitempty" jsonschema:"max entries (default 100)"`
}

type mcpLimitInput struct {
	Limit int `json:"limit,omitempty"`
}

type mcpAlertInput struct {
	Name        string  `json:"name"`
	Description string  `json:"description,omitempty"`
	Metric      string  `json:"metric" jsonschema:"metric name, e.g. queue_depth, failure_rate, memory_mb"`
	Condition   string  `json:"condition" jsonschema:"gt, lt or rate_gt"`
	Threshold   float64 `json:"threshold"`
	WindowSecs  int     `json:"windowSecs,omitempty"`
	CooldownSec int     `json:"cooldownSec,omitempty"`
	Severity    string  `json:"severity,omitempty" jsonschema:"info, warning or critical"`
	WebhookURL  string  `json:"webhookUrl,omitempty"`
}

type mcpAlertFiringsInput struct {
	RuleID string `json:"ruleId,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type mcpRetentionInput struct {
	RetentionDays int `json:"retentionDays" jsonschema:"delete finished tasks older than this many days"`
}

func buildBatchTaskInputs(specs []mcpTaskInput) []models.BatchTaskInput {
	inputs := make([]models.BatchTaskInput, 0, len(specs))
	for _, t := range specs {
		p := t.params(false)
		inputs = append(inputs, models.BatchTaskInput{
			Name:            p.Name,
			URL:             p.URL,
			Steps:           p.Steps,
			Proxy:           p.ProxyConfig,
			Priority:        p.Priority,
			Timeout:         p.Timeout,
			Tags:            p.Tags,
			LoggingPolicy:    p.LoggingPolicy,
			IsolatedBrowser:  p.IsolatedBrowser,
			BrowserProfileID: p.BrowserProfileID,
			SkipHistorySeed:  p.SkipHistorySeed,
		})
	}
	return inputs
}

func summarizeBatchWait(batchID string, group *models.BatchGroup, progress models.BatchProgress, tasks []models.Task, finished bool) mcpBatchWaitResult {
	proxies := make(map[string]struct{}, len(tasks))
	pids := make(map[int]struct{}, len(tasks))
	for _, t := range tasks {
		if t.AssignedProxy != "" {
			proxies[t.AssignedProxy] = struct{}{}
		} else if t.Result != nil && t.Result.AssignedProxy != "" {
			proxies[t.Result.AssignedProxy] = struct{}{}
		}
		if t.BrowserPID > 0 {
			pids[t.BrowserPID] = struct{}{}
		} else if t.Result != nil && t.Result.BrowserPID > 0 {
			pids[t.Result.BrowserPID] = struct{}{}
		}
	}
	return mcpBatchWaitResult{
		Finished:            finished,
		BatchID:             batchID,
		Batch:               group,
		Progress:            progress,
		Tasks:               tasks,
		DistinctProxies:     len(proxies),
		DistinctBrowserPIDs: len(pids),
	}
}

func (in mcpBatchFromFlowInput) toAdvancedInput(forceAutoStart bool) models.AdvancedBatchInput {
	adv := models.AdvancedBatchInput{
		FlowID:             in.FlowID,
		URLs:               in.URLs,
		NamingTemplate:     in.NamingTemplate,
		Priority:           in.Priority,
		Proxies:            in.Proxies,
		Tags:               in.Tags,
		ProxyCountry:       in.ProxyCountry,
		ProxyFallback:      in.ProxyFallback,
		UniqueProxyPerTask: in.UniqueProxyPerTask,
		IsolatedProcess:    in.IsolatedProcess,
		BrowserProfileID:   in.BrowserProfileID,
		SkipHistorySeed:    in.SkipHistorySeed,
		AutoStart:          in.AutoStart || forceAutoStart,
		Timeout:            in.Timeout,
	}
	if in.Proxy != nil {
		adv.Proxy = *in.Proxy
	}
	return adv
}

func registerBatchAndFlowTools(s *mcp.Server, a *App) {
	addMCPTool(s, "create_batch", "Create many tasks as one batch, optionally assigning 1 unique proxy and 1 isolated Chrome process per task.", func(_ context.Context, in mcpBatchInput) (any, error) {
		_, tasks, err := a.createBatchWithOptions(buildBatchTaskInputs(in.Tasks), in.AutoStart, in.UniqueProxyPerTask, in.IsolatedProcess)
		return tasks, err
	})
	addMCPTool(s, "run_batch", "Create a batch of tasks, start them in parallel, wait until all finish, and return results plus distinct proxy and Chrome PID counts.", func(ctx context.Context, in mcpRunBatchInput) (any, error) {
		group, _, err := a.createBatchWithOptions(buildBatchTaskInputs(in.Tasks), true, in.UniqueProxyPerTask, in.IsolatedProcess)
		if err != nil {
			return nil, err
		}
		progress, tasks, finished, err := a.waitForBatch(ctx, group.ID, in.WaitTimeoutSec)
		if err != nil {
			return nil, err
		}
		return summarizeBatchWait(group.ID, &group, progress, tasks, finished), nil
	})
	addMCPTool(s, "create_batch_from_flow", "Create one task per URL from a recorded flow, supporting unique proxies and isolated Chrome processes.", func(_ context.Context, in mcpBatchFromFlowInput) (any, error) {
		return a.CreateBatchFromFlow(in.toAdvancedInput(false))
	})
	addMCPTool(s, "run_batch_from_flow", "Create and run a flow-based batch in parallel, await completion, and return results plus distinct proxy and Chrome PID counts.", func(ctx context.Context, in mcpRunBatchFromFlowInput) (any, error) {
		group, err := a.CreateBatchFromFlow(in.toAdvancedInput(true))
		if err != nil {
			return nil, err
		}
		progress, tasks, finished, err := a.waitForBatch(ctx, group.ID, in.WaitTimeoutSec)
		if err != nil {
			return nil, err
		}
		return summarizeBatchWait(group.ID, &group, progress, tasks, finished), nil
	})
	addMCPTool(s, "wait_for_batch", "Block until every task in a batch reaches a terminal status or timeout.", func(ctx context.Context, in mcpWaitInput) (any, error) {
		progress, tasks, finished, err := a.waitForBatch(ctx, in.ID, in.WaitTimeoutSec)
		if err != nil {
			return nil, err
		}
		return summarizeBatchWait(in.ID, nil, progress, tasks, finished), nil
	})
	addMCPTool(s, "create_repeated_task", "Generate parameterized repeated tasks as a batch with optional per-process unique proxies and Chrome isolation.", func(_ context.Context, in mcpRepeatTaskInput) (any, error) {
		req := models.RepeatTaskInput{
			Name:               in.Name,
			URL:                in.URL,
			Steps:              in.Steps,
			Repeat:             in.Repeat,
			UniqueProxyPerTask: in.UniqueProxyPerTask,
			IsolatedProcess:    in.IsolatedProcess,
			BrowserProfileID:   in.BrowserProfileID,
			SkipHistorySeed:    in.SkipHistorySeed,
			Priority:           in.Priority,
			AutoStart:          in.AutoStart,
			Tags:               in.Tags,
			Timeout:            in.Timeout,
			LoggingPolicy:      in.LoggingPolicy,
		}
		if req.Priority == 0 {
			req.Priority = int(models.PriorityNormal)
		}
		if in.Proxy != nil {
			req.ProxyConfig = *in.Proxy
		}
		return a.CreateRepeatedTask(req)
	})
	addMCPTool(s, "list_batches", "List batch groups.", func(context.Context, mcpEmpty) (any, error) { return a.ListBatchGroups() })
	addMCPTool(s, "get_batch_progress", "Progress counters for a batch.", func(_ context.Context, in mcpID) (any, error) { return a.GetBatchProgress(in.ID) })
	addMCPTool(s, "pause_batch", "Pause queued tasks of a batch.", func(_ context.Context, in mcpID) (any, error) { return "paused", a.PauseBatch(in.ID) })
	addMCPTool(s, "resume_batch", "Resume a paused batch.", func(_ context.Context, in mcpID) (any, error) { return "resumed", a.ResumeBatch(in.ID) })
	addMCPTool(s, "retry_failed_batch", "Re-queue the failed tasks of a batch.", func(_ context.Context, in mcpID) (any, error) { return a.RetryFailedBatch(in.ID) })

	addMCPTool(s, "list_flows", "List recorded flows.", func(context.Context, mcpEmpty) (any, error) { return a.ListRecordedFlows() })
	addMCPTool(s, "get_flow", "Get a recorded flow with its steps.", func(_ context.Context, in mcpID) (any, error) { return a.GetRecordedFlow(in.ID) })
	addMCPTool(s, "delete_flow", "Delete a recorded flow.", func(_ context.Context, in mcpID) (any, error) { return "deleted", a.DeleteRecordedFlow(in.ID) })
	addMCPTool(s, "create_task_from_flow", "Create a task from a recorded flow.", func(_ context.Context, in mcpFlowTaskInput) (any, error) {
		p := CreateTaskFromFlowParams{FlowID: in.FlowID, Name: in.Name, URL: in.URL, Priority: in.Priority, Tags: in.Tags, AutoStart: in.AutoStart, IsolatedBrowser: in.IsolatedBrowser, BrowserProfileID: in.BrowserProfileID, SkipHistorySeed: in.SkipHistorySeed}
		if in.Proxy != nil {
			p.ProxyConfig = *in.Proxy
		}
		return a.CreateTaskFromFlow(p)
	})
	addMCPTool(s, "play_flow", "Run a recorded flow immediately as a task, optionally with proxy and isolated Chrome process.", func(_ context.Context, in mcpPlayFlowInput) (any, error) {
		var proxyCfg models.ProxyConfig
		if in.Proxy != nil {
			proxyCfg = *in.Proxy
		}
		return a.PlayRecordedFlowFull(in.FlowID, in.URL, in.Timeout, nil, proxyCfg, in.IsolatedBrowser, in.BrowserProfileID, in.SkipHistorySeed)
	})
	addMCPTool(s, "import_flow", "Import an exported flow or task JSON file from disk.", func(_ context.Context, in mcpPathInput) (any, error) { return a.ImportFlowWithWarnings(in.Path) })
	addMCPTool(s, "export_flow", "Export a recorded flow to a JSON file and return its path.", func(_ context.Context, in mcpID) (any, error) { return a.ExportFlow(in.ID) })

	addMCPTool(s, "list_schedules", "List cron schedules.", func(context.Context, mcpEmpty) (any, error) { return a.ListSchedules() })
	addMCPTool(s, "create_schedule", "Schedule a recorded flow with a cron expression.", func(_ context.Context, in mcpScheduleInput) (any, error) {
		return a.CreateSchedule(ScheduleParams{Name: in.Name, CronExpr: in.CronExpr, FlowID: in.FlowID, URL: in.URL, Priority: in.Priority, Tags: in.Tags})
	})
	addMCPTool(s, "toggle_schedule", "Enable or disable a schedule.", func(_ context.Context, in mcpToggleInput) (any, error) {
		return "ok", a.ToggleSchedule(in.ID, in.Enabled)
	})
	addMCPTool(s, "delete_schedule", "Delete a schedule.", func(_ context.Context, in mcpID) (any, error) { return "deleted", a.DeleteSchedule(in.ID) })
}

func registerInfraTools(s *mcp.Server, a *App) {
	addMCPTool(s, "list_proxies", "List configured proxies with health and active reservations.", func(context.Context, mcpEmpty) (any, error) { return a.ListProxies() })
	addMCPTool(s, "add_proxy", "Add a proxy to the pool.", func(_ context.Context, in mcpProxyInput) (any, error) {
		protocol := in.Protocol
		if protocol == "" {
			protocol = "http"
		}
		return a.AddProxyWithRateLimit(in.Server, protocol, in.Username, in.Password, in.Geo, in.MaxRequestsPerMinute)
	})
	addMCPTool(s, "bulk_add_proxies", "Add multiple proxies into the pool at once.", func(_ context.Context, in mcpBulkProxiesInput) (any, error) {
		return a.BulkAddProxies(in.Proxies)
	})
	addMCPTool(s, "check_proxies_health", "Run an immediate health check across all proxies in the pool.", func(context.Context, mcpEmpty) (any, error) {
		return a.CheckProxiesHealth()
	})
	addMCPTool(s, "check_proxy_health", "Run an immediate health check for a single proxy ID.", func(_ context.Context, in mcpID) (any, error) {
		return a.CheckProxyHealth(in.ID)
	})
	addMCPTool(s, "list_proxy_country_stats", "Summarize proxy counts, active leases, and fallbacks per country.", func(context.Context, mcpEmpty) (any, error) {
		return a.ListProxyCountryStats()
	})
	addMCPTool(s, "list_proxy_routing_presets", "List saved proxy routing presets.", func(context.Context, mcpEmpty) (any, error) {
		return a.ListProxyRoutingPresets()
	})
	addMCPTool(s, "create_proxy_routing_preset", "Save a reusable proxy routing preset.", func(_ context.Context, in mcpProxyPresetInput) (any, error) {
		return a.CreateProxyRoutingPreset(in.Name, in.Country, in.Fallback, in.RandomByCountry)
	})
	addMCPTool(s, "delete_proxy_routing_preset", "Delete a saved proxy routing preset.", func(_ context.Context, in mcpID) (any, error) {
		return "deleted", a.DeleteProxyRoutingPreset(in.ID)
	})
	addMCPTool(s, "get_local_proxy_gateway_stats", "Inspect local SOCKS5/HTTP proxy gateway endpoints and error counters.", func(context.Context, mcpEmpty) (any, error) {
		return a.GetLocalProxyGatewayStats()
	})
	addMCPTool(s, "get_runtime_config", "Get current concurrency, browser pool, process-per-task, and unique-proxy runtime config.", func(context.Context, mcpEmpty) (any, error) {
		return a.GetRuntimeConfig(), nil
	})
	addMCPTool(s, "update_runtime_config", "Update concurrency, browser pool, process-per-task, and unique-proxy runtime config live.", func(_ context.Context, in RuntimeConfig) (any, error) {
		return a.UpdateRuntimeConfig(in)
	})
	addMCPTool(s, "delete_proxy", "Remove a proxy.", func(_ context.Context, in mcpID) (any, error) { return "deleted", a.DeleteProxy(in.ID) })

	addMCPTool(s, "list_plugins", "Loaded plugins with their actions, hooks, capabilities and runtime status.", func(context.Context, mcpEmpty) (any, error) { return a.ListPlugins(), nil })
	addMCPTool(s, "reload_plugins", "Restart all plugins and load newly installed ones from the plugins directory.", func(context.Context, mcpEmpty) (any, error) { return a.ReloadPlugins() })

	addMCPTool(s, "get_observability", "One snapshot of everything: health, queue, browser pools, plugins, per-action step latency and errors, slow steps, recent errors, active alerts, runtime.", func(context.Context, mcpEmpty) (any, error) {
		return a.GetObservabilitySnapshot(), nil
	})
	addMCPTool(s, "get_queue_metrics", "Queue counters: running, queued, totals, persistence depth and backpressure.", func(context.Context, mcpEmpty) (any, error) { return a.GetQueueMetrics(), nil })
	addMCPTool(s, "get_system_health", "Overall health status.", func(context.Context, mcpEmpty) (any, error) { return a.GetSystemHealth(), nil })
	addMCPTool(s, "get_prometheus_metrics", "All metrics in Prometheus text format.", func(context.Context, mcpEmpty) (any, error) { return a.GetEnhancedPrometheusMetrics(), nil })
	addMCPTool(s, "get_logs", "Structured application logs, optionally filtered by task, batch or level.", func(_ context.Context, in mcpLogsInput) (any, error) {
		limit := in.Limit
		if limit <= 0 {
			limit = 100
		}
		switch {
		case in.TaskID != "":
			return a.GetLogsByTaskID(in.TaskID, limit), nil
		case in.BatchID != "":
			return a.GetLogsByBatchID(in.BatchID, limit), nil
		case in.Level != "":
			return a.GetLogsByLevel(in.Level, limit), nil
		default:
			return a.GetRecentLogs(limit), nil
		}
	})
	addMCPTool(s, "get_recent_errors", "Most recent step error contexts.", func(_ context.Context, in mcpLimitInput) (any, error) {
		return a.GetRecentErrors(max(in.Limit, 1)), nil
	})
	addMCPTool(s, "get_audit_trail", "Audit trail of lifecycle events for a task.", func(_ context.Context, in mcpID) (any, error) { return a.GetAuditTrail(in.ID, 200) })
	addMCPTool(s, "list_alert_rules", "List alert rules.", func(context.Context, mcpEmpty) (any, error) { return a.ListAlertRules() })
	addMCPTool(s, "create_alert_rule", "Create an alert rule evaluated by the monitor.", func(_ context.Context, in mcpAlertInput) (any, error) {
		severity := models.AlertSeverity(strings.ToLower(in.Severity))
		if severity == "" {
			severity = "warning"
		}
		rule := models.AlertRule{ID: fmt.Sprintf("mcp-%d", time.Now().UnixNano()), Name: in.Name, Description: in.Description, Metric: in.Metric,
			Cond: in.Condition, Threshold: in.Threshold, Window: in.WindowSecs, Cooldown: time.Duration(in.CooldownSec) * time.Second,
			Severity: severity, Enabled: true, WebhookURL: in.WebhookURL}
		if err := a.CreateAlertRule(rule); err != nil {
			return nil, err
		}
		return rule, nil
	})
	addMCPTool(s, "delete_alert_rule", "Delete an alert rule.", func(_ context.Context, in mcpID) (any, error) { return "deleted", a.DeleteAlertRule(in.ID) })
	addMCPTool(s, "get_active_alerts", "Alerts currently firing.", func(context.Context, mcpEmpty) (any, error) { return a.GetActiveAlerts() })
	addMCPTool(s, "list_alert_firings", "History of alert firings.", func(_ context.Context, in mcpAlertFiringsInput) (any, error) {
		return a.ListAlertFirings(in.RuleID, max(in.Limit, 50))
	})
	addMCPTool(s, "purge_old_data", "Delete finished tasks older than the retention period.", func(_ context.Context, in mcpRetentionInput) (any, error) {
		return a.PurgeOldData(in.RetentionDays)
	})
}

func newMCPServer(a *App, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: mcpServerName, Title: "FlowPilot browser automation", Version: version}, &mcp.ServerOptions{
		Instructions: "FlowPilot runs browser automation tasks in visible browser windows (1 isolated Chromium OS process per task and 1 unique active proxy per process when enabled). " +
			"Typical parallel loop: bulk_add_proxies -> check_proxies_health -> update_runtime_config -> run_batch / run_batch_from_flow -> get_observability.",
	})
	registerTaskTools(s, a)
	registerBatchAndFlowTools(s, a)
	registerInfraTools(s, a)
	registerBrowserProfileTools(s, a)
	s.AddResource(&mcp.Resource{URI: "flowpilot://observability", Name: "observability", Title: "Observability snapshot", MIMEType: "application/json"},
		jsonResource(func() any { return a.GetObservabilitySnapshot() }))
	s.AddResource(&mcp.Resource{URI: "flowpilot://metrics", Name: "metrics", Title: "Prometheus metrics", MIMEType: "text/plain"},
		func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "text/plain", Text: a.GetEnhancedPrometheusMetrics()}}}, nil
		})
	return s
}
