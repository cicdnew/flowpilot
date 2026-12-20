package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"flowpilot/internal/batch"
	"flowpilot/internal/browser"
	"flowpilot/internal/captcha"
	"flowpilot/internal/crypto"
	"flowpilot/internal/database"
	"flowpilot/internal/localproxy"
	"flowpilot/internal/logs"
	"flowpilot/internal/models"
	"flowpilot/internal/monitoring"
	"flowpilot/internal/plugin"
	"flowpilot/internal/proxy"
	"flowpilot/internal/proxyprovider"
	"flowpilot/internal/queue"
	"flowpilot/internal/recorder"
	"flowpilot/internal/repeat"
	"flowpilot/internal/scheduler"
)

type AppConfig struct {
	QueueConcurrency      int
	ProxyConcurrency      int
	BrowserPoolSize       int
	BrowserMaxTabs        int
	ProcessPerTask        bool
	UniqueProxyPerProcess bool
	SeedIsolatedHistory   bool
	SeedFullProfile       bool
	DefaultBrowserProfile string
	RetentionDays         int
	HealthCheckInterval    int
	HealthCheckConcurrency int
	MaxProxyFailures       int
	ProxyCooldownSeconds   int
	HealthCheckURL         string
	ProxyMode              string
	ProxyStrategy          string
	AutoRotateOnFail       bool
	ProxyAutoSyncEnabled   bool
	CaptureStepLogs       bool
	CaptureNetworkLogs    bool
	CaptureScreenshots    bool
	MaxExecutionLogs      int
	RetryBackoffBaseMs    int
	LogSlogLevel          string
	MetricsAddr           string
}

type RuntimeConfig struct {
	QueueConcurrency      int  `json:"queueConcurrency"`
	ProxyConcurrency      int  `json:"proxyConcurrency"`
	BrowserPoolSize       int  `json:"browserPoolSize"`
	BrowserMaxTabs        int  `json:"browserMaxTabs"`
	ProcessPerTask        bool `json:"processPerTask"`
	UniqueProxyPerProcess bool `json:"uniqueProxyPerProcess"`
}

func DefaultAppConfig() AppConfig {
	return AppConfig{
		QueueConcurrency:      200,
		ProxyConcurrency:      80,
		BrowserPoolSize:       100,
		BrowserMaxTabs:        1,
		ProcessPerTask:        true,
		UniqueProxyPerProcess: false,
		SeedIsolatedHistory:   true,
		SeedFullProfile:       false,
		DefaultBrowserProfile: "default",
		RetentionDays:          90,
		HealthCheckInterval:    30,
		HealthCheckConcurrency: 50,
		MaxProxyFailures:       2,
		ProxyCooldownSeconds:   60,
		HealthCheckURL:         "https://api.ipify.org?format=json",
		ProxyMode:              string(models.ProxyModeAuto),
		ProxyStrategy:          string(models.RotationWeightedBest),
		AutoRotateOnFail:       true,
		ProxyAutoSyncEnabled:   true,

		CaptureStepLogs:    true,
		CaptureNetworkLogs: false,
		CaptureScreenshots: false,
		MaxExecutionLogs:   250,
		RetryBackoffBaseMs: 5000,
		LogSlogLevel:       "info",
		MetricsAddr:        defaultMetricsAddr(),
	}
}

type App struct {
	ctx               context.Context //nolint:godre:S8242 -- stored by Wails runtime in startup()
	db                *database.DB
	runner            *browser.Runner
	pool              *browser.BrowserPool
	queue             *queue.Queue
	proxyManager      *proxy.Manager
	proxyProviderSvc  *proxyprovider.Service
	localProxyManager *localproxy.Manager
	profileStore      *browser.ProfileStore
	manualBrowser     *browser.ManualBrowserManager
	scheduler         *scheduler.Scheduler
	dataDir           string
	batchEngine       *batch.Engine
	repeatEngine      *repeat.Engine
	monitor           *monitoring.Monitor
	logger            *monitoring.StructuredLogger
	logExporter       *logs.Exporter
	config            AppConfig
	initErr           error
	metricsMu         sync.Mutex
	metricsServer     *http.Server
	metricsListener   net.Listener

	noGUI           bool
	mcpHTTP         *mcpHTTPServer
	dataDirOverride string

	plugins        *plugin.Registry
	pluginMu       sync.Mutex
	pluginReloadMu sync.Mutex
	pluginErrors   []string

	recorderMu     sync.Mutex
	activeRecorder *recorder.Recorder
	recorderCancel context.CancelFunc
	recordedSteps  []models.RecordedStep

	configMu      sync.Mutex
	configPath    string
	configModTime time.Time
}

const errStartupFailed = "startup failed: %v"

func NewApp() *App {
	return &App{config: DefaultAppConfig()}
}

func (a *App) ready() error {
	if a.initErr != nil {
		return fmt.Errorf("app not initialized: %w", a.initErr)
	}
	return nil
}

func (a *App) loadConfigFromDisk() error {
	a.configMu.Lock()
	configPath := a.configPath
	cfg := a.config
	a.configMu.Unlock()
	if configPath == "" {
		return nil
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			cfg.MetricsAddr = normalizeMetricsAddr(cfg.MetricsAddr)
			a.configMu.Lock()
			a.config = cfg
			a.configMu.Unlock()
			return nil
		}
		return fmt.Errorf("read config file: %w", err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("parse config file: %w", err)
	}
	cfg.MetricsAddr = normalizeMetricsAddr(cfg.MetricsAddr)
	if cfg.LogSlogLevel == "" {
		cfg.LogSlogLevel = DefaultAppConfig().LogSlogLevel
	}
	if cfg.ProxyMode == "" {
		cfg.ProxyMode = string(models.ProxyModeAuto)
	}
	if cfg.ProxyStrategy == "" {
		cfg.ProxyStrategy = string(models.RotationWeightedBest)
	}
	if cfg.HealthCheckConcurrency <= 0 {
		cfg.HealthCheckConcurrency = 50
	}
	if cfg.ProxyCooldownSeconds < 0 {
		cfg.ProxyCooldownSeconds = 60
	}
	a.configMu.Lock()
	a.config = cfg
	a.configMu.Unlock()
	return nil
}

// startupFail sets a.initErr, logs the failure, and signals the caller to return.
func (a *App) startupFail(ctx context.Context, err error) {
	a.initErr = err
	logErrorf(ctx, errStartupFailed, err)
}

// initDataDir resolves the home directory and creates the app data directory.
func (a *App) initDataDir() error {
	if a.dataDirOverride != "" {
		a.dataDir = a.dataDirOverride
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("get home directory: %w", err)
		}
		a.dataDir = filepath.Join(home, ".flowpilot")
	}
	if err := os.MkdirAll(a.dataDir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	return nil
}

// initDatabase resolves the database config from env vars and opens the database.
func (a *App) initDatabase() error {
	dbConfig := database.DatabaseConfig{URL: filepath.Join(a.dataDir, "tasks.db")}
	if databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL")); databaseURL != "" {
		dbConfig.URL = databaseURL
		dbConfig.AuthToken = strings.TrimSpace(os.Getenv("TURSO_AUTH_TOKEN"))
		dbConfig.LocalPath = strings.TrimSpace(os.Getenv("DATABASE_PATH"))
	} else if databasePath := strings.TrimSpace(os.Getenv("DATABASE_PATH")); databasePath != "" {
		dbConfig.URL = databasePath
	}
	db, err := database.NewWithConfig(dbConfig)
	if err != nil {
		return fmt.Errorf("init database: %w", err)
	}
	a.db = db
	return nil
}

// initCaptchaAndProxies sets up captcha solver and proxy manager (S3776)
func (a *App) initCaptchaAndProxies(ctx context.Context) error {
	captchaConfig, err := a.db.GetActiveCaptchaConfig(a.ctx)
	if err == nil && captchaConfig != nil {
		solver, solverErr := captcha.NewSolver(*captchaConfig)
		if solverErr == nil {
			a.runner.SetCaptchaSolver(solver)
		}
	}

	strategy := models.RotationStrategy(a.config.ProxyStrategy)
	if strategy == "" {
		strategy = models.RotationWeightedBest
	}
	a.proxyManager = proxy.NewManager(a.db, models.ProxyPoolConfig{
		Strategy:               strategy,
		HealthCheckInterval:    a.config.HealthCheckInterval,
		HealthCheckConcurrency: a.config.HealthCheckConcurrency,
		MaxFailures:            a.config.MaxProxyFailures,
		CooldownSeconds:        a.config.ProxyCooldownSeconds,
		HealthCheckURL:         a.config.HealthCheckURL,
	})
	go a.proxyManager.StartHealthChecks(ctx)

	a.proxyProviderSvc = proxyprovider.NewService(a.db, a.proxyManager)
	if a.config.ProxyAutoSyncEnabled {
		go a.proxyProviderSvc.StartAutoSync(ctx)
	}
	return nil
}

// initQueueAndBatch sets up task queue and batch engine (S3776)
func (a *App) initQueueAndBatch(ctx context.Context) error {
	a.queue = queue.New(a.db, a.runner, a.config.QueueConcurrency, func(event models.TaskEvent) {
		safeWailsEmit(ctx, "task:event", event)
	})
	a.queue.SetProxyManager(a.proxyManager)
	a.queue.SetProxyConcurrencyLimit(a.config.ProxyConcurrency)
	a.queue.SetUniqueProxyPerProcess(a.config.UniqueProxyPerProcess)
	a.queue.SetRetryBackoffBaseMs(a.config.RetryBackoffBaseMs)

	if err := a.queue.RecoverStaleTasks(ctx); err != nil {
		logWarningf(ctx, "recover stale tasks: %v", err)
	}

	a.batchEngine = batch.New(a.db)
	a.repeatEngine = repeat.New(a.db)

	// Initialize monitoring
	a.monitor = monitoring.New()
	a.logger = monitoring.NewStructuredLogger(monitoring.LogLevelInfo, 10000)
	a.setupDefaultAlerts()

	// Wire monitor and logger to queue and runner
	a.queue.SetMonitor(a.monitor)
	a.runner.SetMonitor(a.monitor)
	a.runner.SetLogger(a.logger)

	// Start monitoring loop
	go a.startMonitoringLoop(ctx)

	return nil
}

// initLogsAndScheduler sets up logging and scheduling (S3776)
func (a *App) initLogsAndScheduler(ctx context.Context) error {
	logsDir := filepath.Join(a.dataDir, "logs")
	logExporter, err := logs.NewExporter(a.db, logsDir)
	if err != nil {
		return fmt.Errorf("init log exporter: %w", err)
	}
	a.logExporter = logExporter

	a.scheduler = scheduler.New(a.db, a, 30*time.Second)
	a.scheduler.Start(ctx)
	a.startMetricsServer(ctx)

	go a.runRetentionCleanup(ctx)
	return nil
}

// startupFinal completes startup and starts watching for config changes (S3776)
func (a *App) startupFinal(ctx context.Context) {
	a.configMu.Lock()
	if info, err := os.Stat(a.configPath); err == nil {
		a.configModTime = info.ModTime()
	} else {
		a.configModTime = time.Time{}
	}
	a.configMu.Unlock()
	go a.watchConfig(ctx)

	logInfof(ctx, "Application started successfully")
}

// initBrowserAndPool sets up browser runner and connection pool (S3776)
func (a *App) initBrowserAndPool(ctx context.Context) error {
	screenshotDir := filepath.Join(a.dataDir, "screenshots")
	runner, err := browser.NewRunner(screenshotDir)
	if err != nil {
		return fmt.Errorf("init browser runner: %w", err)
	}
	a.runner = runner
	a.localProxyManager = localproxy.NewManager(5 * time.Minute)
	a.runner.SetLocalProxyManager(a.localProxyManager)
	a.runner.SetProxyMode(models.ProxyMode(a.config.ProxyMode))
	profileStore, err := browser.NewProfileStore(a.dataDir)
	if err != nil {
		return fmt.Errorf("init browser profile store: %w", err)
	}
	if a.config.DefaultBrowserProfile != "" {
		_ = profileStore.SetDefaultProfile(a.config.DefaultBrowserProfile)
	}
	a.profileStore = profileStore
	a.runner.SetProfileStore(profileStore)
	a.runner.SetSeedConfig(a.config.SeedIsolatedHistory, a.config.SeedFullProfile)
	a.manualBrowser = browser.NewManualBrowserManager(profileStore, a.localProxyManager)

	stepLogs := a.config.CaptureStepLogs
	networkLogs := a.config.CaptureNetworkLogs
	screenshots := a.config.CaptureScreenshots
	a.runner.SetDefaultLoggingPolicy(models.TaskLoggingPolicy{
		CaptureStepLogs:    &stepLogs,
		CaptureNetworkLogs: &networkLogs,
		CaptureScreenshots: &screenshots,
		MaxExecutionLogs:   a.config.MaxExecutionLogs,
	})

	a.runner.SetProcessPerTask(a.config.ProcessPerTask)
	pool := browser.NewBrowserPool(browser.PoolConfig{
		Size:    a.config.BrowserPoolSize,
		MaxTabs: a.config.BrowserMaxTabs,
	}, browser.HeadedAllocatorOptions())
	a.pool = pool
	a.runner.SetPool(pool)
	return nil
}

// initStartupPhase1 performs initial setup (dirs, config, crypto, db) (S3776)
func (a *App) initStartupPhase1(ctx context.Context) error {
	if err := a.initDataDir(); err != nil {
		return err
	}

	a.configMu.Lock()
	a.configPath = filepath.Join(a.dataDir, "config.json")
	a.configMu.Unlock()
	if err := a.loadConfigFromDisk(); err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	wailsRuntimeLoggingEnabled.Store(!a.noGUI)
	a.configMu.Lock()
	logLevel := a.config.LogSlogLevel
	a.configMu.Unlock()
	logs.Init(logLevel)

	if err := crypto.InitKey(a.dataDir); err != nil {
		return fmt.Errorf("init encryption: %w", err)
	}

	return a.initDatabase()
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx

	if err := a.initStartupPhase1(ctx); err != nil {
		a.startupFail(ctx, err)
		return
	}

	if err := a.initBrowserAndPool(ctx); err != nil {
		a.startupFail(ctx, err)
		return
	}
	a.runner.SetPluginRegistry(a.pluginRegistry())
	a.initPlugins(ctx)
	a.startEmbeddedMCP()

	if err := a.initCaptchaAndProxies(ctx); err != nil {
		a.startupFail(ctx, err)
		return
	}

	if err := a.initQueueAndBatch(ctx); err != nil {
		a.startupFail(ctx, err)
		return
	}

	if err := a.initLogsAndScheduler(ctx); err != nil {
		a.initErr = err
		logErrorf(ctx, errStartupFailed, a.initErr)
		return
	}

	a.startupFinal(ctx)
}

func (a *App) runRetentionCleanup(ctx context.Context) {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()

	a.purgeOnce()

	for {
		select {
		case <-ticker.C:
			a.purgeOnce()
		case <-ctx.Done():
			return
		}
	}
}

func (a *App) purgeOnce() {
	if a.db == nil {
		return
	}
	n, err := a.db.PurgeOldRecords(a.ctx, a.config.RetentionDays)
	if err != nil {
		logWarningf(a.ctx, "retention cleanup error: %v", err)
		return
	}
	if n > 0 {
		logInfof(a.ctx, "retention cleanup purged %d old records", n)
	}
}

// watchConfig polls the config file every 30 seconds for changes (by mtime).
// If the file has been modified, it reloads hot-reloadable settings:
// ProxyConcurrency, HealthCheckInterval, and HealthCheckURL are applied live.
// QueueConcurrency and BrowserPoolSize changes are logged as requiring a restart.
func (a *App) watchConfig(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			a.checkAndReloadConfig(ctx)
		case <-ctx.Done():
			return
		}
	}
}

func (a *App) checkAndReloadConfig(ctx context.Context) {
	a.configMu.Lock()
	configPath := a.configPath
	lastMod := a.configModTime
	a.configMu.Unlock()

	if configPath == "" {
		return
	}

	info, err := os.Stat(configPath)
	if err != nil {
		return
	}
	if !info.ModTime().After(lastMod) {
		return
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		logWarningf(ctx, "config hot-reload: read file: %v", err)
		return
	}

	var newCfg AppConfig
	if err := json.Unmarshal(data, &newCfg); err != nil {
		logWarningf(ctx, "config hot-reload: parse JSON: %v", err)
		return
	}

	a.configMu.Lock()
	a.configModTime = info.ModTime()
	old := a.config // value copy taken under lock; safe to use after Unlock
	if newCfg.ProxyConcurrency != 0 {
		a.config.ProxyConcurrency = newCfg.ProxyConcurrency
	}
	if newCfg.HealthCheckInterval != 0 {
		a.config.HealthCheckInterval = newCfg.HealthCheckInterval
	}
	if newCfg.HealthCheckURL != "" {
		a.config.HealthCheckURL = newCfg.HealthCheckURL
	}
	if newCfg.MetricsAddr != "" {
		a.config.MetricsAddr = normalizeMetricsAddr(newCfg.MetricsAddr)
	}
	a.configMu.Unlock()

	if newCfg.QueueConcurrency != 0 && newCfg.QueueConcurrency != old.QueueConcurrency {
		logInfof(ctx, "config hot-reload: QueueConcurrency changed (%d → %d): restart required", old.QueueConcurrency, newCfg.QueueConcurrency)
	}
	if newCfg.BrowserPoolSize != 0 && newCfg.BrowserPoolSize != old.BrowserPoolSize {
		logInfof(ctx, "config hot-reload: BrowserPoolSize changed (%d → %d): restart required", old.BrowserPoolSize, newCfg.BrowserPoolSize)
	}

	if newCfg.ProxyConcurrency != 0 && newCfg.ProxyConcurrency != old.ProxyConcurrency {
		if a.queue != nil {
			a.queue.SetProxyConcurrencyLimit(newCfg.ProxyConcurrency)
		}
		logInfof(ctx, "config hot-reload: ProxyConcurrency updated (%d → %d)", old.ProxyConcurrency, newCfg.ProxyConcurrency)
	}

	a.applyHealthCheckReload(ctx, old, newCfg)
}

func (a *App) GetRuntimeConfig() RuntimeConfig {
	a.configMu.Lock()
	defer a.configMu.Unlock()
	return RuntimeConfig{
		QueueConcurrency:      a.config.QueueConcurrency,
		ProxyConcurrency:      a.config.ProxyConcurrency,
		BrowserPoolSize:       a.config.BrowserPoolSize,
		BrowserMaxTabs:        a.config.BrowserMaxTabs,
		ProcessPerTask:        a.config.ProcessPerTask,
		UniqueProxyPerProcess: a.config.UniqueProxyPerProcess,
	}
}

func (a *App) UpdateRuntimeConfig(cfg RuntimeConfig) (RuntimeConfig, error) {
	if err := a.ready(); err != nil {
		return RuntimeConfig{}, err
	}
	if cfg.QueueConcurrency < 1 || cfg.QueueConcurrency > 500 {
		return RuntimeConfig{}, fmt.Errorf("queueConcurrency must be between 1 and 500")
	}
	if cfg.ProxyConcurrency < 1 || cfg.ProxyConcurrency > 500 {
		return RuntimeConfig{}, fmt.Errorf("proxyConcurrency must be between 1 and 500")
	}
	if cfg.BrowserPoolSize < 1 || cfg.BrowserPoolSize > browser.MaxPoolSize {
		return RuntimeConfig{}, fmt.Errorf("browserPoolSize must be between 1 and %d", browser.MaxPoolSize)
	}
	if cfg.BrowserMaxTabs < 1 || cfg.BrowserMaxTabs > 100 {
		return RuntimeConfig{}, fmt.Errorf("browserMaxTabs must be between 1 and 100")
	}

	a.configMu.Lock()
	oldPoolChanged := a.config.BrowserPoolSize != cfg.BrowserPoolSize || a.config.BrowserMaxTabs != cfg.BrowserMaxTabs
	a.config.QueueConcurrency = cfg.QueueConcurrency
	a.config.ProxyConcurrency = cfg.ProxyConcurrency
	a.config.BrowserPoolSize = cfg.BrowserPoolSize
	a.config.BrowserMaxTabs = cfg.BrowserMaxTabs
	a.config.ProcessPerTask = cfg.ProcessPerTask
	a.config.UniqueProxyPerProcess = cfg.UniqueProxyPerProcess
	configPath := a.configPath
	fullCopy := a.config
	a.configMu.Unlock()

	if a.runner != nil {
		a.runner.SetProcessPerTask(cfg.ProcessPerTask)
		if oldPoolChanged && a.pool != nil {
			oldPool := a.pool
			newPool := browser.NewBrowserPool(browser.PoolConfig{
				Size:    cfg.BrowserPoolSize,
				MaxTabs: cfg.BrowserMaxTabs,
			}, oldPool.Options())
			a.pool = newPool
			a.runner.SetPool(newPool)
			oldPool.Stop()
		}
	}
	if a.queue != nil {
		a.queue.SetMaxConcurrency(cfg.QueueConcurrency)
		a.queue.SetProxyConcurrencyLimit(cfg.ProxyConcurrency)
		a.queue.SetUniqueProxyPerProcess(cfg.UniqueProxyPerProcess)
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
	return a.GetRuntimeConfig(), nil
}

// applyHealthCheckReload updates the proxy manager health-check config if relevant fields changed.
func (a *App) applyHealthCheckReload(ctx context.Context, old, newCfg AppConfig) {
	intervalChanged := newCfg.HealthCheckInterval != 0 && newCfg.HealthCheckInterval != old.HealthCheckInterval
	urlChanged := newCfg.HealthCheckURL != "" && newCfg.HealthCheckURL != old.HealthCheckURL
	if (!intervalChanged && !urlChanged) || a.proxyManager == nil {
		return
	}
	interval := old.HealthCheckInterval
	if newCfg.HealthCheckInterval != 0 {
		interval = newCfg.HealthCheckInterval
	}
	url := old.HealthCheckURL
	if newCfg.HealthCheckURL != "" {
		url = newCfg.HealthCheckURL
	}
	a.proxyManager.UpdateHealthCheckConfig(interval, url)
	logInfof(ctx, "config hot-reload: HealthCheck updated (interval=%ds, url=%s)", interval, url)
}

func (a *App) cleanup() {
	a.recorderMu.Lock()
	if a.activeRecorder != nil {
		a.activeRecorder.Stop()
	}
	if a.recorderCancel != nil {
		a.recorderCancel()
	}
	a.recorderMu.Unlock()
	if a.scheduler != nil {
		a.scheduler.Stop()
	}
	if a.queue != nil {
		a.queue.SetDrainTimeout(30 * time.Second)
		a.queue.Stop()
	}
	a.stopMetricsServer(a.ctx)
	a.mcpHTTP.Close()
	a.shutdownPlugins()
	if a.manualBrowser != nil {
		_ = a.manualBrowser.Stop()
	}
	if a.runner != nil {
		a.runner.StopProxyPools()
	}
	if a.pool != nil {
		a.pool.Stop()
	}
	if a.proxyProviderSvc != nil {
		a.proxyProviderSvc.Stop()
	}
	if a.proxyManager != nil {
		a.proxyManager.Stop()
	}
	if a.localProxyManager != nil {
		a.localProxyManager.Stop()
	}
	if a.db != nil {
		a.db.Close()
	}
}

func (a *App) shutdown(ctx context.Context) {
	a.cleanup()
}

// getTaskMetrics returns the latest in-memory task metrics snapshot.
func (a *App) getTaskMetrics() models.TaskMetrics {
	if a.queue == nil {
		return models.TaskMetrics{}
	}
	return a.queue.TaskMetrics()
}

func (a *App) shutdownFromSignal() {
	a.cleanup()
}

// GetRecentErrors returns the most recent error contexts.
func (a *App) GetRecentErrors(limit int) []string {
	if a.monitor == nil {
		return nil
	}
	return a.monitor.GetRecentErrors(limit)
}
