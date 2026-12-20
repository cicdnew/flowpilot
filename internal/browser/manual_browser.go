package browser

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/chromedp"

	"flowpilot/internal/localproxy"
	"flowpilot/internal/models"
	"flowpilot/internal/validation"
)

// ManualBrowserManager supervises an interactive headed Chrome window bound to a persistent profile
// so users can browse manually to build history/cookies and export or seed isolated runs.
type ManualBrowserManager struct {
	mu          sync.Mutex
	store       *ProfileStore
	localProxy  *localproxy.Manager
	extraOpts   []chromedp.ExecAllocatorOption
	running     bool
	profileID   string
	profileName string
	pid         int
	url         string
	proxyServer string
	startedAt   *time.Time
	allocCancel context.CancelFunc
	browserCtx  context.Context
	cancelTask  context.CancelFunc
	sessionID   uint64
	stopping    bool
}

// NewManualBrowserManager creates a manual browser supervisor backed by store.
func NewManualBrowserManager(store *ProfileStore, localProxyMgr *localproxy.Manager) *ManualBrowserManager {
	return &ManualBrowserManager{
		store:      store,
		localProxy: localProxyMgr,
	}
}

// SetExtraAllocatorOptions appends allocator options (used in tests for fakeChrome or sandbox flags).
func (m *ManualBrowserManager) SetExtraAllocatorOptions(opts ...chromedp.ExecAllocatorOption) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.extraOpts = append([]chromedp.ExecAllocatorOption(nil), opts...)
}

// IsProfileOpen reports whether a live manual Chrome session is currently using profileID.
func (m *ManualBrowserManager) IsProfileOpen(profileID string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running && m.profileID == profileID
}

// Status returns the live status of the manual Chrome session.
func (m *ManualBrowserManager) Status() models.ManualBrowserStatus {
	if m == nil {
		return models.ManualBrowserStatus{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var startedCopy *time.Time
	if m.startedAt != nil {
		t := *m.startedAt
		startedCopy = &t
	}
	return models.ManualBrowserStatus{
		Running:     m.running,
		ProfileID:   m.profileID,
		ProfileName: m.profileName,
		PID:         m.pid,
		URL:         m.url,
		ProxyServer: m.proxyServer,
		StartedAt:   startedCopy,
	}
}

// Launch opens a headed manual Chrome window bound to the requested profile.
// Any prior manual Chrome session is gracefully stopped first so SQLite flushes cleanly.
func (m *ManualBrowserManager) Launch(parentCtx context.Context, input models.ManualBrowserLaunchInput) (models.ManualBrowserStatus, error) {
	if m == nil || m.store == nil {
		return models.ManualBrowserStatus{}, fmt.Errorf("manual browser manager not initialized")
	}
	if err := validation.ValidateProxyConfig(input.Proxy); err != nil {
		return models.ManualBrowserStatus{}, err
	}
	startURL := strings.TrimSpace(input.StartURL)
	if startURL != "" {
		if err := validation.ValidateTaskURL(startURL); err != nil {
			return models.ManualBrowserStatus{}, fmt.Errorf("startUrl: %w", err)
		}
	}

	resolvedID := strings.TrimSpace(input.ProfileID)
	if resolvedID == "" {
		resolvedID = m.store.DefaultProfileID()
	}
	profileDir, err := m.store.ProfileDir(resolvedID)
	if err != nil {
		return models.ManualBrowserStatus{}, err
	}
	profList, _ := m.store.ReadHistory(resolvedID, "", 1)

	_ = m.Stop()

	effectiveProxy := input.Proxy
	hasAuth := input.Proxy.Username != "" || input.Proxy.Password != ""
	if m.localProxy != nil && input.Proxy.Server != "" && hasAuth {
		if ep, epErr := m.localProxy.Endpoint(input.Proxy); epErr == nil {
			effectiveProxy = ep
		}
	}

	m.mu.Lock()
	extra := append([]chromedp.ExecAllocatorOption(nil), m.extraOpts...)
	m.mu.Unlock()

	opts := HeadedAllocatorOptions()
	opts = append(opts,
		chromedp.Flag("enable-automation", false),
		chromedp.UserDataDir(profileDir),
	)
	if effectiveProxy.Server != "" {
		opts = append(opts, chromedp.ProxyServer(formatProxyAddress(effectiveProxy)))
	}
	opts = append(opts, extra...)

	lifeCtx, lifeCancel := context.WithCancel(parentCtx)
	allocCtx, execCancel := chromedp.NewExecAllocator(lifeCtx, withAutomationFlags(opts)...)
	browserCtx, browserCancel := newBrowserContext(allocCtx)
	cleanupAll := func() {
		browserCancel()
		execCancel()
		lifeCancel()
	}

	warmCtx, warmCancel := context.WithTimeout(lifeCtx, browserDialTimeout)
	defer warmCancel()
	if err := warmBrowserContext(warmCtx, browserCtx); err != nil {
		cleanupAll()
		return models.ManualBrowserStatus{}, fmt.Errorf("launch manual browser: %w", err)
	}
	if startURL != "" {
		navCtx, navCancel := context.WithTimeout(browserCtx, defaultTimeout)
		navErr := chromedp.Run(navCtx, chromedp.Navigate(startURL), chromedp.WaitReady("body", chromedp.ByQuery))
		navCancel()
		if navErr != nil {
			_ = chromedp.Cancel(browserCtx)
			cleanupAll()
			return models.ManualBrowserStatus{}, fmt.Errorf("navigate manual browser to %s: %w", startURL, navErr)
		}
	}

	pid := browserProcessPID(browserCtx)
	now := time.Now()

	m.mu.Lock()
	m.sessionID++
	sid := m.sessionID
	m.running = true
	m.stopping = false
	m.profileID = resolvedID
	m.profileName = profList.ProfileName
	m.pid = pid
	m.url = startURL
	m.proxyServer = input.Proxy.Server
	m.startedAt = &now
	m.browserCtx = browserCtx
	m.cancelTask = browserCancel
	m.allocCancel = func() {
		execCancel()
		lifeCancel()
	}
	status := m.statusLocked()
	m.mu.Unlock()

	m.watchBrowserClose(sid, pid, browserCtx, cleanupAll)
	return status, nil
}

func (m *ManualBrowserManager) statusLocked() models.ManualBrowserStatus {
	var startedCopy *time.Time
	if m.startedAt != nil {
		t := *m.startedAt
		startedCopy = &t
	}
	return models.ManualBrowserStatus{
		Running:     m.running,
		ProfileID:   m.profileID,
		ProfileName: m.profileName,
		PID:         m.pid,
		URL:         m.url,
		ProxyServer: m.proxyServer,
		StartedAt:   startedCopy,
	}
}

func (m *ManualBrowserManager) watchBrowserClose(sid uint64, pid int, browserCtx context.Context, cleanup func()) {
	c := chromedp.FromContext(browserCtx)
	if c == nil || c.Browser == nil {
		return
	}
	go func() {
		<-c.Browser.LostConnection
		m.mu.Lock()
		stopOwned := m.sessionID != sid || m.stopping
		m.mu.Unlock()
		if stopOwned {
			return
		}
		waitForProcessExit(pid, 5*time.Second)
		cleanup()
		m.mu.Lock()
		if m.sessionID == sid && m.running {
			m.clearSessionLocked()
		}
		m.mu.Unlock()
	}()
}

func waitForProcessExit(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		proc, err := os.FindProcess(pid)
		if err != nil {
			return
		}
		if err := proc.Signal(syscall.Signal(0)); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// CaptureCookies reads live cookies from the running manual Chrome window into portable seed storage.
func (m *ManualBrowserManager) CaptureCookies() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if !m.running || m.browserCtx == nil {
		m.mu.Unlock()
		return nil
	}
	ctx := m.browserCtx
	pid := m.profileID
	m.mu.Unlock()

	c := chromedp.FromContext(ctx)
	if c == nil || c.Target == nil {
		return nil
	}
	opCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cookies, err := storage.GetCookies().Do(cdp.WithExecutor(opCtx, c.Target))
	if err != nil {
		return fmt.Errorf("capture manual browser cookies: %w", err)
	}
	converted := convertCDPCookies(cookies)
	if len(converted) == 0 {
		return nil
	}
	return m.store.SavePortableCookies(pid, converted)
}

// Stop closes the active manual browser session cleanly so Chrome flushes SQLite history and cookies to disk.
func (m *ManualBrowserManager) Stop() error {
	if m == nil {
		return nil
	}
	_ = m.CaptureCookies()

	m.mu.Lock()
	if !m.running {
		m.mu.Unlock()
		return nil
	}
	m.stopping = true
	pid := m.pid
	bCtx := m.browserCtx
	bCancel := m.cancelTask
	aCancel := m.allocCancel
	m.clearSessionLocked()
	m.mu.Unlock()

	if bCtx != nil {
		tCtx, tCancel := context.WithTimeout(bCtx, 10*time.Second)
		_ = chromedp.Cancel(tCtx)
		tCancel()
	}
	waitForProcessExit(pid, 5*time.Second)
	if bCancel != nil {
		bCancel()
	}
	if aCancel != nil {
		aCancel()
	}
	return nil
}

func (m *ManualBrowserManager) clearSessionLocked() {
	m.running = false
	m.pid = 0
	m.browserCtx = nil
	m.cancelTask = nil
	m.allocCancel = nil
}

func convertCDPCookies(in []*network.Cookie) []models.BrowserCookieEntry {
	out := make([]models.BrowserCookieEntry, 0, len(in))
	for _, c := range in {
		if c == nil || c.Name == "" || c.Domain == "" {
			continue
		}
		out = append(out, models.BrowserCookieEntry{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     c.Path,
			Expires:  c.Expires,
			HTTPOnly: c.HTTPOnly,
			Secure:   c.Secure,
			SameSite: string(c.SameSite),
		})
	}
	return out
}
