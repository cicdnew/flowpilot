package browser

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"encoding/json"
	"log/slog"

	"flowpilot/internal/captcha"
	"flowpilot/internal/localproxy"
	"flowpilot/internal/logs"
	"flowpilot/internal/models"
	"flowpilot/internal/monitoring"
	"flowpilot/internal/plugin"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

const defaultTimeout = 60 * time.Second

const logTaskLog = "task log"

const (
	MaxEvalScriptSize        = 10_000
	maxEvalScriptSizeDisplay = "10000"
)

var errEvalScriptTooLarge = fmt.Errorf("eval script exceeds maximum allowed size of %s bytes", maxEvalScriptSizeDisplay)

var errEvalScriptEmpty = errors.New("eval script must not be empty")

var ErrEvalNotAllowed = errors.New("eval action is not allowed: runner has allowEval=false")

var dangerousPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bchild_process\b`),
	regexp.MustCompile(`(?i)\brequire\s*\(`),
	regexp.MustCompile(`(?i)\bprocess\s*\.\s*exit\b`),
	regexp.MustCompile(`(?i)\bprocess\s*\.\s*env\b`),
	regexp.MustCompile(`(?i)\bfs\s*\.\s*(read|write|unlink|mkdir|rmdir)`),
	regexp.MustCompile(`(?i)\b__dirname\b`),
	regexp.MustCompile(`(?i)\b__filename\b`),
}

type debugController struct {
	pauseCh  chan struct{} // closed when resuming
	mu       sync.Mutex
	paused   bool
	pauseNew chan struct{}
}

func newDebugController() *debugController {
	return &debugController{
		pauseNew: make(chan struct{}, 1),
	}
}

func (dc *debugController) pause() {
	dc.mu.Lock()
	if !dc.paused {
		dc.paused = true
		dc.pauseCh = make(chan struct{})
	}
	dc.mu.Unlock()
}

func (dc *debugController) resume() {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if dc.paused {
		dc.paused = false
		close(dc.pauseCh)
		dc.pauseCh = nil
	}
}

func (dc *debugController) step() {
	dc.resume()
}

func (dc *debugController) waitIfPaused(ctx context.Context) error {
	dc.mu.Lock()
	ch := dc.pauseCh
	dc.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ch:
		return nil
	}
}

var errEvalScriptTooManyFunctions = errors.New("eval script contains too many nested function declarations (max 5)")

var functionKeywordPattern = regexp.MustCompile(`\bfunction\b`)

func validateEvalScript(script string) error {
	if strings.TrimSpace(script) == "" {
		return errEvalScriptEmpty
	}
	if len(script) > MaxEvalScriptSize {
		return errEvalScriptTooLarge
	}
	for _, pat := range dangerousPatterns {
		if pat.MatchString(script) {
			return fmt.Errorf("eval script contains blocked pattern: %s", pat.String())
		}
	}
	if matches := functionKeywordPattern.FindAllString(script, -1); len(matches) > 5 {
		return errEvalScriptTooManyFunctions
	}
	return nil
}

// Runner executes browser automation tasks using chromedp.
type resolvedLoggingPolicy struct {
	captureStepLogs    bool
	captureNetworkLogs bool
	captureScreenshots bool
	maxExecutionLogs   int
}

type Runner struct {
	screenshotDir       string
	allowEval           atomic.Bool
	headless            atomic.Bool
	processPerTask      atomic.Bool
	seedIsolatedHistory atomic.Bool
	seedFullProfile     atomic.Bool
	activeIsolated      atomic.Int64
	exec                Executor
	debugCtrl           *debugController
	plugins             atomic.Pointer[plugin.Registry]

	mu                   sync.Mutex
	captchaSolver        captcha.Solver
	pool                 *BrowserPool
	proxyPools           map[string]*BrowserPool
	localProxyManager    *localproxy.Manager
	proxyMode            models.ProxyMode
	profileStore         *ProfileStore
	defaultLoggingPolicy models.TaskLoggingPolicy

	monitor *monitoring.Monitor
	logger  *monitoring.StructuredLogger
}

// NewRunner creates a new browser runner. Eval steps are blocked by default.
func NewRunner(screenshotDir string) (*Runner, error) {
	if err := os.MkdirAll(screenshotDir, 0o700); err != nil {
		return nil, fmt.Errorf("create screenshot dir: %w", err)
	}
	r := &Runner{screenshotDir: screenshotDir, exec: chromeExecutor{}}
	r.allowEval.Store(false)
	r.seedIsolatedHistory.Store(true)
	r.seedFullProfile.Store(false)
	r.debugCtrl = newDebugController()
	return r, nil
}

// SetHeadless configures process-level headless execution (e.g. for server agents).
func (r *Runner) SetHeadless(headless bool) {
	r.headless.Store(headless)
}

// IsHeadless reports whether the runner launches Chrome in headless mode.
func (r *Runner) IsHeadless() bool {
	return r.headless.Load()
}

// SetProcessPerTask configures launching an isolated Chromium OS process for every task.
func (r *Runner) SetProcessPerTask(enabled bool) {
	r.processPerTask.Store(enabled)
}

// IsProcessPerTask reports whether each task launches an isolated Chromium process.
func (r *Runner) IsProcessPerTask() bool {
	return r.processPerTask.Load()
}

// ActiveIsolatedBrowsers returns the count of isolated task browser processes currently running.
func (r *Runner) ActiveIsolatedBrowsers() int {
	return int(r.activeIsolated.Load())
}

// SetProfileStore attaches the manual/imported browser profile store used to seed isolated processes.
func (r *Runner) SetProfileStore(store *ProfileStore) {
	r.mu.Lock()
	r.profileStore = store
	r.mu.Unlock()
}

// SetSeedConfig toggles default history and full-profile seeding for isolated Chrome processes.
func (r *Runner) SetSeedConfig(history, fullProfile bool) {
	r.seedIsolatedHistory.Store(history)
	r.seedFullProfile.Store(fullProfile)
}

// SeedConfig returns whether isolated processes seed history and/or full Chrome profiles by default.
func (r *Runner) SeedConfig() (bool, bool) {
	return r.seedIsolatedHistory.Load(), r.seedFullProfile.Load()
}

// SetCaptchaSolver sets the CAPTCHA solver used by solve_captcha steps.
func (r *Runner) SetCaptchaSolver(solver captcha.Solver) {
	r.mu.Lock()
	r.captchaSolver = solver
	r.mu.Unlock()
}

// SetAllowEval configures whether the runner permits eval step execution.
func (r *Runner) SetAllowEval(allow bool) {
	r.allowEval.Store(allow)
}

// SetPool attaches a browser pool for reusing Chrome processes across tasks.
func (r *Runner) SetPool(p *BrowserPool) {
	r.stopProxyPools()
	r.mu.Lock()
	r.pool = p
	if r.proxyPools == nil {
		r.proxyPools = make(map[string]*BrowserPool)
	}
	r.mu.Unlock()
}

func (r *Runner) SetLocalProxyManager(m *localproxy.Manager) {
	r.mu.Lock()
	r.localProxyManager = m
	r.mu.Unlock()
}

// SetProxyMode configures native direct vs local multiplexed gateway routing.
func (r *Runner) SetProxyMode(mode models.ProxyMode) {
	r.mu.Lock()
	switch mode {
	case models.ProxyModeAuto, models.ProxyModeGateway, models.ProxyModeDirect:
		r.proxyMode = mode
	default:
		r.proxyMode = models.ProxyModeAuto
	}
	r.mu.Unlock()
}

func (r *Runner) ProxyMode() models.ProxyMode {
	r.mu.Lock()
	mode := r.proxyMode
	r.mu.Unlock()
	if mode == "" {
		return models.ProxyModeAuto
	}
	return mode
}

func (r *Runner) resolveEffectiveProxy(upstream models.ProxyConfig, localMgr *localproxy.Manager, result *models.TaskResult) models.ProxyConfig {
	if upstream.Server == "" {
		return upstream
	}
	mode := r.ProxyMode()
	hasAuth := upstream.Username != "" || upstream.Password != ""
	// Native Chrome direct path for unauthenticated proxies eliminates local relay & CDP Fetch overhead.
	if mode == models.ProxyModeDirect || (mode == models.ProxyModeAuto && !hasAuth) {
		return upstream
	}
	if localMgr == nil {
		return upstream
	}
	localProxy, err := localMgr.Endpoint(upstream)
	if err != nil {
		if result != nil {
			r.addLog(result, "warn", fmt.Sprintf("local proxy endpoint unavailable, using upstream proxy directly: %v", err))
		}
		return upstream
	}
	return localProxy
}

func (r *Runner) SetDefaultLoggingPolicy(policy models.TaskLoggingPolicy) {
	r.mu.Lock()
	r.defaultLoggingPolicy = policy
	r.mu.Unlock()
}

// SetMonitor attaches a monitoring instance for collecting step durations and errors.
func (r *Runner) SetMonitor(m *monitoring.Monitor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.monitor = m
}

// SetLogger attaches a structured logger for in-memory log aggregation.
func (r *Runner) SetLogger(l *monitoring.StructuredLogger) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logger = l
}

func (r *Runner) resolveLoggingPolicy(task models.Task) resolvedLoggingPolicy {
	resolved := resolvedLoggingPolicy{
		captureStepLogs:    true,
		captureNetworkLogs: true,
		captureScreenshots: true,
		maxExecutionLogs:   1000,
	}
	r.mu.Lock()
	defaultPolicy := r.defaultLoggingPolicy
	r.mu.Unlock()
	if defaultPolicy.CaptureStepLogs != nil {
		resolved.captureStepLogs = *defaultPolicy.CaptureStepLogs
	}
	if defaultPolicy.CaptureNetworkLogs != nil {
		resolved.captureNetworkLogs = *defaultPolicy.CaptureNetworkLogs
	}
	if defaultPolicy.CaptureScreenshots != nil {
		resolved.captureScreenshots = *defaultPolicy.CaptureScreenshots
	}
	if defaultPolicy.MaxExecutionLogs > 0 {
		resolved.maxExecutionLogs = defaultPolicy.MaxExecutionLogs
	}
	if task.LoggingPolicy != nil {
		if task.LoggingPolicy.CaptureStepLogs != nil {
			resolved.captureStepLogs = *task.LoggingPolicy.CaptureStepLogs
		}
		if task.LoggingPolicy.CaptureNetworkLogs != nil {
			resolved.captureNetworkLogs = *task.LoggingPolicy.CaptureNetworkLogs
		}
		if task.LoggingPolicy.CaptureScreenshots != nil {
			resolved.captureScreenshots = *task.LoggingPolicy.CaptureScreenshots
		}
		if task.LoggingPolicy.MaxExecutionLogs > 0 {
			resolved.maxExecutionLogs = task.LoggingPolicy.MaxExecutionLogs
		}
	}
	return resolved
}

func (r *Runner) isChromeExecutor() bool {
	_, ok := r.exec.(chromeExecutor)
	return ok
}

func (r *Runner) acquireIsolatedBrowserContext(ctx context.Context, effectiveProxy models.ProxyConfig, basePool *BrowserPool) (context.Context, context.CancelFunc, error) {
	browserCtx, _, cancel, err := r.acquireIsolatedBrowserContextWithSeed(ctx, models.Task{}, effectiveProxy, basePool)
	return browserCtx, cancel, err
}

func (r *Runner) acquireIsolatedBrowserContextWithSeed(ctx context.Context, task models.Task, effectiveProxy models.ProxyConfig, basePool *BrowserPool) (context.Context, *ProfileSeedPayload, context.CancelFunc, error) {
	var opts []chromedp.ExecAllocatorOption
	if basePool != nil {
		opts = basePool.Options()
	} else {
		opts = DefaultAllocatorOptions(r.headless.Load())
	}
	if effectiveProxy.Server != "" {
		opts = append(opts, chromedp.ProxyServer(formatProxyAddress(effectiveProxy)))
	}

	var seedPayload *ProfileSeedPayload
	var seedUserDataDir string
	r.mu.Lock()
	store := r.profileStore
	r.mu.Unlock()
	if store != nil && !task.SkipHistorySeed && (r.seedIsolatedHistory.Load() || r.seedFullProfile.Load()) {
		tmpDir, err := os.MkdirTemp("", "flowpilot-seed-*")
		if err != nil {
			return nil, nil, nil, fmt.Errorf("create seed temp dir: %w", err)
		}
		payload, err := store.MaterializeSeed(task.BrowserProfileID, tmpDir, r.seedIsolatedHistory.Load(), r.seedFullProfile.Load())
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, nil, nil, fmt.Errorf("prepare browser profile seed: %w", err)
		}
		if payload != nil {
			seedPayload = payload
			seedUserDataDir = tmpDir
			opts = append(opts, chromedp.UserDataDir(seedUserDataDir))
		} else {
			_ = os.RemoveAll(tmpDir)
		}
	}

	r.activeIsolated.Add(1)
	allocCtx, execCancel := chromedp.NewExecAllocator(ctx, withAutomationFlags(opts)...)
	browserCtx, browserCancel := newBrowserContext(allocCtx)
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			browserCancel()
			execCancel()
			if seedUserDataDir != "" {
				_ = os.RemoveAll(seedUserDataDir)
			}
			r.activeIsolated.Add(-1)
		})
	}
	if r.isChromeExecutor() {
		if err := warmBrowserContext(ctx, browserCtx); err != nil {
			cleanup()
			return nil, nil, nil, err
		}
	}
	return browserCtx, seedPayload, cleanup, nil
}

// acquireBrowserContext resolves a browser context either from a pool or by
// creating an isolated allocator. The caller must call the returned cancel func.
func (r *Runner) acquireBrowserContext(ctx context.Context, isolated bool, effectiveProxy models.ProxyConfig, basePool *BrowserPool, result *models.TaskResult, start time.Time) (context.Context, context.CancelFunc, bool, error) {
	browserCtx, _, cancel, sharedMultiTab, err := r.acquireTaskBrowserContext(ctx, models.Task{IsolatedBrowser: isolated}, effectiveProxy, basePool, result, start)
	return browserCtx, cancel, sharedMultiTab, err
}

func (r *Runner) acquireTaskBrowserContext(ctx context.Context, task models.Task, effectiveProxy models.ProxyConfig, basePool *BrowserPool, result *models.TaskResult, start time.Time) (context.Context, *ProfileSeedPayload, context.CancelFunc, bool, error) {
	if task.IsolatedBrowser || r.processPerTask.Load() {
		browserCtx, seedPayload, cancel, err := r.acquireIsolatedBrowserContextWithSeed(ctx, task, effectiveProxy, basePool)
		if err != nil {
			result.Duration = time.Since(start)
			result.Error = fmt.Sprintf("launch isolated browser: %v", err)
			r.addLog(result, "error", result.Error)
			return nil, nil, nil, false, err
		}
		if effectiveProxy.Server != "" {
			r.addLog(result, "info", fmt.Sprintf("isolated Chrome process via proxy %s", effectiveProxy.Server))
		} else {
			r.addLog(result, "info", "isolated Chrome process launched")
		}
		if seedPayload != nil {
			r.addLog(result, "info", fmt.Sprintf("seeded isolated Chrome process from profile %s", seedPayload.ProfileID))
		}
		return browserCtx, seedPayload, cancel, false, nil
	}
	if pool := r.getPoolForProxy(effectiveProxy); pool != nil {
		browserCtx, poolRelease, err := pool.Acquire(ctx)
		if err != nil {
			result.Duration = time.Since(start)
			result.Error = fmt.Sprintf("acquire browser from pool: %v", err)
			r.addLog(result, "error", result.Error)
			return nil, nil, nil, false, err
		}
		if effectiveProxy.Server != "" {
			r.addLog(result, "info", fmt.Sprintf("using proxy browser pool for %s", effectiveProxy.Server))
		} else if basePool != nil {
			r.addLog(result, "info", "using shared browser pool")
		}
		sharedMultiTab := pool.Config().MaxTabs > 1
		taskTabCtx, cancelTaskTab := context.WithCancel(browserCtx)
		stopWatchingTask := context.AfterFunc(ctx, cancelTaskTab)
		return taskTabCtx, nil, func() {
			stopWatchingTask()
			cancelTaskTab()
			poolRelease()
		}, sharedMultiTab, nil
	}
	allocCtx, allocCancel := r.createAllocator(ctx, effectiveProxy)
	browserCtx, browserCancel := newBrowserContext(allocCtx)
	cleanup := func() {
		browserCancel()
		allocCancel()
	}
	if r.isChromeExecutor() {
		if err := warmBrowserContext(ctx, browserCtx); err != nil {
			cleanup()
			result.Duration = time.Since(start)
			result.Error = fmt.Sprintf("launch browser: %v", err)
			r.addLog(result, "error", result.Error)
			return nil, nil, nil, false, err
		}
	}
	return browserCtx, nil, cleanup, false, nil
}

func browserProcessPID(ctx context.Context) int {
	c := chromedp.FromContext(ctx)
	if c == nil || c.Browser == nil {
		return 0
	}
	if proc := c.Browser.Process(); proc != nil {
		return proc.Pid
	}
	return 0
}

// setupNetworkLogging configures network logging if enabled (S3776)
func (r *Runner) setupNetworkLogging(ctx context.Context, taskID string, policy resolvedLoggingPolicy, result *models.TaskResult) (*logs.NetworkLogger, error) {
	if !policy.captureNetworkLogs {
		return nil, nil
	}

	netLogger := logs.NewNetworkLogger(taskID)
	chromedp.ListenTarget(ctx, func(ev interface{}) {
		switch e := ev.(type) {
		case *network.EventRequestWillBeSent:
			netLogger.HandleRequestWillBeSent(e)
		case *network.EventResponseReceived:
			netLogger.HandleResponseReceived(e)
		case *network.EventLoadingFinished:
			netLogger.HandleLoadingFinished(e, nil)
		case *network.EventLoadingFailed:
			netLogger.HandleLoadingFailed(e.RequestID)
		}
	})

	if r.isChromeExecutor() {
		if err := chromedp.Run(ctx, network.Enable()); err != nil {
			if c := chromedp.FromContext(ctx); c == nil || c.Browser == nil {
				return netLogger, fmt.Errorf("launch browser for network logging: %w", err)
			}
			r.addLog(result, "warn", fmt.Sprintf("enable network logging: %v", err))
		}
	}
	return netLogger, nil
}

// RunTask executes a single task with its own browser context and proxy.
func (r *Runner) RunTask(ctx context.Context, task models.Task) (result *models.TaskResult, err error) {
	start := time.Now()
	policy := r.resolveLoggingPolicy(task)
	result = &models.TaskResult{
		TaskID:           task.ID,
		ExtractedData:    make(map[string]string),
		LogLimit:         policy.maxExecutionLogs,
		AssignedProxy:    task.AssignedProxy,
		AssignedProxyGeo: task.AssignedProxyGeo,
	}
	if result.AssignedProxy == "" && task.Proxy.Server != "" {
		result.AssignedProxy = formatProxyAddress(task.Proxy)
		if !strings.Contains(result.AssignedProxy, "://") {
			result.AssignedProxy = "http://" + result.AssignedProxy
		}
		result.AssignedProxyGeo = task.Proxy.Geo
	}

	// Setup inline panic recovery to protect entire function execution (S3776)
	defer func() {
		if p := recover(); p != nil {
			pErr, ok := p.(error)
			if ok && strings.Contains(pErr.Error(), "close of closed channel") {
				r.addLog(result, "warn", "chromedp upstream panic recovered: close of closed channel")
				return
			}
			panicMsg := fmt.Sprintf("unexpected browser panic: %v", p)
			result.Error = panicMsg
			result.Duration = time.Since(start)
			r.addLog(result, "error", panicMsg)
			err = fmt.Errorf("browser panic: %v", p)
		}
	}()

	var browserCtx context.Context
	var browserCancel context.CancelFunc

	r.mu.Lock()
	basePool := r.pool
	localProxyManager := r.localProxyManager
	r.mu.Unlock()

	effectiveProxy := r.resolveEffectiveProxy(task.Proxy, localProxyManager, result)

	var sharedMultiTab bool
	var seedPayload *ProfileSeedPayload
	browserCtx, seedPayload, browserCancel, sharedMultiTab, err = r.acquireTaskBrowserContext(ctx, task, effectiveProxy, basePool, result, start)
	if err != nil {
		return result, err
	}
	defer browserCancel()

	netLogger, netErr := r.setupNetworkLogging(browserCtx, task.ID, policy, result)
	if netErr != nil {
		result.Duration = time.Since(start)
		result.Error = netErr.Error()
		r.addLog(result, "error", result.Error)
		return result, netErr
	}

	isolatedProcess := task.IsolatedBrowser || r.processPerTask.Load()
	if !isolatedProcess && !sharedMultiTab && r.isChromeExecutor() {
		if err := ClearCookies(browserCtx); err != nil {
			r.addLog(result, "warn", fmt.Sprintf("clear cookies: %v", err))
			if c := chromedp.FromContext(browserCtx); c == nil || c.Browser == nil {
				result.Duration = time.Since(start)
				result.Error = fmt.Sprintf("launch browser: %v", err)
				return result, err
			}
		}
	}
	if pid := browserProcessPID(browserCtx); pid > 0 {
		result.BrowserPID = pid
	}

	if seedPayload != nil && r.isChromeExecutor() {
		if len(seedPayload.Cookies) > 0 {
			if err := applyPortableSeedCookies(browserCtx, seedPayload.Cookies); err != nil {
				r.addLog(result, "warn", fmt.Sprintf("seed cookies: %v", err))
			}
		}
		if len(seedPayload.LocalStorage) > 0 || len(seedPayload.SessionStorage) > 0 {
			if err := registerOriginStorageSeed(browserCtx, seedPayload); err != nil {
				r.addLog(result, "warn", fmt.Sprintf("seed storage: %v", err))
			}
		}
	}

	if effectiveProxy.Username != "" {
		if err := r.setupProxyAuth(browserCtx, effectiveProxy); err != nil {
			if pid := browserProcessPID(browserCtx); pid > 0 {
				result.BrowserPID = pid
			}
			result.Duration = time.Since(start)
			result.Error = fmt.Sprintf("proxy auth setup failed: %v", err)
			r.addLog(result, "error", result.Error)
			return result, err
		}
	}

	runErr := r.runSteps(browserCtx, task, task.Steps, result, netLogger, policy)
	if pid := browserProcessPID(browserCtx); pid > 0 {
		result.BrowserPID = pid
	}
	if runErr != nil {
		if netLogger != nil {
			result.NetworkLogs = netLogger.Logs()
		}
		result.Duration = time.Since(start)
		return result, runErr
	}

	if netLogger != nil {
		result.NetworkLogs = netLogger.Logs()
	}
	result.Success = true
	result.Duration = time.Since(start)
	r.addLog(result, "info", fmt.Sprintf("task completed in %s", result.Duration))
	return result, nil
}

// createAllocator builds a chromedp allocator with safe option copying and optional proxy.
func (r *Runner) createAllocator(ctx context.Context, proxyConfig models.ProxyConfig) (context.Context, context.CancelFunc) {
	opts := DefaultAllocatorOptions(r.headless.Load())

	if proxyConfig.Server != "" {
		opts = append(opts, chromedp.ProxyServer(formatProxyAddress(proxyConfig)))
	}

	return chromedp.NewExecAllocator(ctx, withAutomationFlags(opts)...)
}

func (r *Runner) runSteps(browserCtx context.Context, task models.Task, steps []models.TaskStep, result *models.TaskResult, netLogger *logs.NetworkLogger, policy resolvedLoggingPolicy) error {
	var stepLogger *logs.StepLogger
	if policy.captureStepLogs {
		stepLogger = logs.NewStepLogger(result.TaskID)
		defer func() { result.StepLogs = stepLogger.Logs() }()
	}

	logs.Logger.Debug("running steps",
		"task_id", result.TaskID,
		"step_count", len(steps),
	)

	labelIndex := buildLabelIndex(steps)

	type loopFrame struct {
		startPC     int
		maxIter     int
		currentIter int
	}
	var loopStack []loopFrame

	type whileFrame struct {
		startPC   int
		maxIter   int
		itersDone int
		condition string
	}
	var whileStack []whileFrame

	vars := result.ExtractedData

	pc := 0
	for pc < len(steps) {
		step := steps[pc]
		if netLogger != nil {
			netLogger.SetStepIndex(pc)
		}
		r.addLog(result, "info", fmt.Sprintf("step %d: %s", pc+1, step.Action))

		switch step.Action {
		case models.ActionLoop:
			maxIter, err := strconv.Atoi(step.Value)
			if err != nil || maxIter <= 0 {
				r.addLog(result, "warn", fmt.Sprintf("step %d: invalid loop count %q, defaulting to 100", pc+1, step.Value))
				maxIter = 100
			}
			loopStack = append(loopStack, loopFrame{startPC: pc, maxIter: maxIter, currentIter: 0})
			pc++
			continue

		case models.ActionEndLoop:
			if len(loopStack) == 0 {
				return fmt.Errorf("step %d: end_loop without matching loop", pc+1)
			}
			top := &loopStack[len(loopStack)-1]
			top.currentIter++
			if top.currentIter < top.maxIter {
				pc = top.startPC + 1
				continue
			}
			loopStack = loopStack[:len(loopStack)-1]
			pc++
			continue

		case models.ActionWhile:
			maxIter := step.MaxLoops
			if maxIter <= 0 {
				maxIter = 1000
			}
			condMet, err := r.evaluateCondition(browserCtx, step, vars)
			if err != nil {
				r.addLog(result, "warn", fmt.Sprintf("step %d while condition error: %v", pc+1, err))
				condMet = false
			}
			if condMet {
				whileStack = append(whileStack, whileFrame{startPC: pc, maxIter: maxIter, itersDone: 0, condition: step.Condition})
				pc++
				continue
			}
			endPC := findEndWhile(steps, pc)
			if endPC < 0 {
				return fmt.Errorf("step %d: no matching end_while found", pc+1)
			}
			pc = endPC + 1
			continue

		case models.ActionEndWhile:
			if len(whileStack) == 0 {
				return fmt.Errorf("step %d: end_while without matching while_condition", pc+1)
			}
			top := &whileStack[len(whileStack)-1]
			top.itersDone++
			if top.itersDone >= top.maxIter {
				whileStack = whileStack[:len(whileStack)-1]
				pc++
				continue
			}
			condStep := steps[top.startPC]
			condMet, err := r.evaluateCondition(browserCtx, condStep, vars)
			if err != nil {
				r.addLog(result, "warn", fmt.Sprintf("step %d end_while condition error: %v", pc+1, err))
				condMet = false
			}
			if condMet {
				pc = top.startPC + 1
				continue
			}
			whileStack = whileStack[:len(whileStack)-1]
			pc++
			continue

		case models.ActionBreakLoop:
			if len(loopStack) == 0 {
				return fmt.Errorf("step %d: break_loop without matching loop", pc+1)
			}
			endPC := findEndLoop(steps, loopStack[len(loopStack)-1].startPC)
			if endPC < 0 {
				return fmt.Errorf("step %d: no matching end_loop found", pc+1)
			}
			loopStack = loopStack[:len(loopStack)-1]
			pc = endPC + 1
			continue

		case models.ActionGoto:
			target, ok := labelIndex[step.JumpTo]
			if !ok {
				return fmt.Errorf("step %d: goto label %q not found", pc+1, step.JumpTo)
			}
			pc = target
			continue

		case models.ActionIfElement, models.ActionIfText, models.ActionIfURL:
			condMet, err := r.evaluateCondition(browserCtx, step, vars)
			if err != nil {
				r.addLog(result, "warn", fmt.Sprintf("step %d condition error: %v", pc+1, err))
				condMet = false
			}
			if condMet && step.JumpTo != "" {
				target, ok := labelIndex[step.JumpTo]
				if !ok {
					return fmt.Errorf("step %d: jumpTo label %q not found", pc+1, step.JumpTo)
				}
				pc = target
				continue
			}
			pc++
			continue
		}

		timeout := defaultTimeout
		if step.Timeout > 0 {
			timeout = time.Duration(step.Timeout) * time.Millisecond
		}
		if step.Action == models.ActionScreenshot && !policy.captureScreenshots {
			r.addLog(result, "info", fmt.Sprintf("step %d screenshot skipped by logging policy", pc+1))
			pc++
			continue
		}

		var startedAt time.Time
		if stepLogger != nil {
			startedAt = stepLogger.StartStep(pc, step.Action, step.Selector, step.Value, "")
		}
		stepCtx, stepCancel := context.WithTimeout(browserCtx, timeout)
		stepStart := time.Now()
		err := r.runPluginStep(stepCtx, pc, step, result)
		stepDuration := time.Since(stepStart)
		durationMs := stepDuration.Milliseconds()
		stepCancel()

		if r.monitor != nil {
			r.monitor.RecordStep(result.TaskID, string(step.Action), pc, stepDuration, err)
		}

		if stepLogger != nil {
			var code models.ErrorCode
			if err != nil {
				code = models.ClassifyError(err)
			}
			stepLogger.EndStep(logs.EndStepParams{
				StepIndex:  pc,
				Action:     step.Action,
				Selector:   step.Selector,
				Value:      step.Value,
				SnapshotID: "",
				Start:      startedAt,
				Err:        err,
				Code:       code,
			})
		}

		if err != nil {
			r.addLog(result, "error", fmt.Sprintf("step %d failed: %v", pc+1, err))
			result.Error = fmt.Sprintf("step %d (%s) failed: %v", pc+1, step.Action, err)

			// Classify error with context and record
			errCode, errCtx := models.ClassifyErrorWithContext(
				err,
				result.TaskID,
				pc,
				string(step.Action),
				step.Selector,
				task.Proxy.Server,
				task.URL,
				durationMs,
				task.RetryCount,
			)
			if r.monitor != nil && errCtx != nil {
				ctxJSON, _ := json.Marshal(errCtx)
				r.monitor.RecordErrorContext(string(ctxJSON))
			}
			if r.logger != nil {
				attrs := []slog.Attr{
					slog.String("taskId", result.TaskID),
					slog.Int("stepIndex", pc),
					slog.String("action", string(step.Action)),
					slog.String("errorCode", string(errCode)),
					slog.Int64("durationMs", durationMs),
				}
				if step.Selector != "" {
					attrs = append(attrs, slog.String("selector", step.Selector))
				}
				if task.Proxy.Server != "" {
					attrs = append(attrs, slog.String("proxyServer", task.Proxy.Server))
				}
				if task.URL != "" {
					attrs = append(attrs, slog.String("url", task.URL))
				}
				r.logger.Error(context.Background(), "step failed", err, attrs...)
			}

			logs.Logger.Error("step failed",
				"task_id", result.TaskID,
				"step_index", pc,
				"action", string(step.Action),
				"error", err.Error(),
			)
			return err
		}

		if r.debugCtrl != nil {
			if err := r.debugCtrl.waitIfPaused(browserCtx); err != nil {
				return err
			}
		}

		if step.Action == models.ActionExtract && step.VarName != "" {
			if val, ok := result.ExtractedData[step.Value]; ok {
				vars[step.VarName] = val
			} else if val, ok := result.ExtractedData[step.Selector]; ok {
				vars[step.VarName] = val
			}
		}

		r.addLog(result, "info", fmt.Sprintf("step %d completed", pc+1))
		pc++
	}
	return nil
}

func applyPortableSeedCookies(ctx context.Context, cookies []models.BrowserCookieEntry) error {
	params := make([]*network.CookieParam, 0, len(cookies))
	for _, c := range cookies {
		if c.Name == "" || c.Domain == "" {
			continue
		}
		path := c.Path
		if path == "" {
			path = "/"
		}
		p := &network.CookieParam{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     path,
			Secure:   c.Secure,
			HTTPOnly: c.HTTPOnly,
			SameSite: network.CookieSameSite(c.SameSite),
		}
		if c.Expires > 0 {
			exp := cdp.TimeSinceEpoch(time.Unix(int64(c.Expires), 0))
			p.Expires = &exp
		}
		params = append(params, p)
	}
	if len(params) == 0 {
		return nil
	}
	return chromedp.Run(ctx, network.SetCookies(params))
}

func registerOriginStorageSeed(ctx context.Context, seed *ProfileSeedPayload) error {
	type originSeed struct {
		LS map[string]string `json:"ls,omitempty"`
		SS map[string]string `json:"ss,omitempty"`
	}
	origins := make(map[string]originSeed)
	for origin, kv := range seed.LocalStorage {
		entry := origins[origin]
		entry.LS = kv
		origins[origin] = entry
	}
	for origin, kv := range seed.SessionStorage {
		entry := origins[origin]
		entry.SS = kv
		origins[origin] = entry
	}
	if len(origins) == 0 {
		return nil
	}
	payload, err := json.Marshal(origins)
	if err != nil {
		return err
	}
	script := `(function(origins){try{var cur=window.location.origin;var e=origins[cur];if(!e)return;window.__fpSeededOrigins=window.__fpSeededOrigins||{};if(window.__fpSeededOrigins[cur])return;window.__fpSeededOrigins[cur]=true;if(e.ls){for(var k in e.ls){if(localStorage.getItem(k)===null)localStorage.setItem(k,e.ls[k]);}}if(e.ss){for(var k in e.ss){if(sessionStorage.getItem(k)===null)sessionStorage.setItem(k,e.ss[k]);}}}catch(err){}})(` + string(payload) + `);`
	return chromedp.Run(ctx, chromedp.ActionFunc(func(execCtx context.Context) error {
		_, err := page.AddScriptToEvaluateOnNewDocument(script).Do(execCtx)
		return err
	}))
}

func (r *Runner) handleProxyAuthRequired(ctx context.Context, requestID fetch.RequestID, proxyConfig models.ProxyConfig) {
	select {
	case <-ctx.Done():
		return
	default:
	}
	c := cdpExecutor(ctx)
	if c == nil {
		return
	}
	if err := fetch.ContinueWithAuth(requestID, &fetch.AuthChallengeResponse{
		Response: fetch.AuthChallengeResponseResponseProvideCredentials,
		Username: proxyConfig.Username,
		Password: proxyConfig.Password,
	}).Do(c); err != nil {
		log.Printf("proxy auth continue failed: %v", err)
	}
}

func (r *Runner) handleProxyRequestPaused(ctx context.Context, requestID fetch.RequestID) {
	select {
	case <-ctx.Done():
		return
	default:
	}
	c := cdpExecutor(ctx)
	if c == nil {
		return
	}
	if err := fetch.ContinueRequest(requestID).Do(c); err != nil {
		log.Printf("proxy request continue failed: %v", err)
	}
}

// cdpExecutor returns a combined context+executor for the given context, or nil if unavailable.
func cdpExecutor(ctx context.Context) context.Context {
	execCtx := chromedp.FromContext(ctx)
	if execCtx == nil || execCtx.Target == nil {
		return nil
	}
	return cdp.WithExecutor(ctx, execCtx.Target)
}

func (r *Runner) setupProxyAuth(ctx context.Context, proxyConfig models.ProxyConfig) error {
	chromedp.ListenTarget(ctx, func(ev any) {
		switch e := ev.(type) {
		case *fetch.EventAuthRequired:
			go r.handleProxyAuthRequired(ctx, e.RequestID, proxyConfig)
		case *fetch.EventRequestPaused:
			go r.handleProxyRequestPaused(ctx, e.RequestID)
		}
	})

	if err := r.exec.Run(ctx, fetch.Enable().WithHandleAuthRequests(true)); err != nil {
		return fmt.Errorf("enable fetch for proxy auth: %w", err)
	}
	return nil
}

func (r *Runner) addLog(result *models.TaskResult, level, message string) {
	timestamp := time.Now()
	result.Logs = append(result.Logs, models.LogEntry{
		Timestamp: timestamp,
		Level:     level,
		Message:   message,
	})
	if result.LogLimit > 0 && len(result.Logs) > result.LogLimit {
		result.Logs = append([]models.LogEntry(nil), result.Logs[len(result.Logs)-result.LogLimit:]...)
	}
	attrs := []any{"task_id", result.TaskID, "level", level, "message", message}
	switch level {
	case "error":
		logs.Logger.Error(logTaskLog, attrs...)
	case "warn":
		logs.Logger.Warn(logTaskLog, attrs...)
	case "debug":
		logs.Logger.Debug(logTaskLog, attrs...)
	default:
		logs.Logger.Info(logTaskLog, attrs...)
	}
}

// ClearCookies clears cookies in a browser context.
func ClearCookies(ctx context.Context) error {
	return chromedp.Run(ctx, network.ClearBrowserCookies())
}
