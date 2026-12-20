package browser

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/chromedp/chromedp"
)

const (
	errPoolStopped    = "browser pool is stopped"
	DefaultPoolSize   = 5
	MaxPoolSize       = 200
	PoolIdleTimeout   = 5 * time.Minute
	PoolDialTimeout   = 30 * time.Second
	PoolCleanupPeriod = 30 * time.Second
)

type pooledBrowser struct {
	allocCtx    context.Context //nolint:godre:S8242 -- browser allocator lifetime context, not a request context
	allocCancel context.CancelFunc
	browserCtx  context.Context // root browser context; parent for new tab contexts; not a request context
	lastUsed    time.Time
	inUse       int
	maxTabs     int
}

type BrowserPool struct {
	mu             sync.Mutex
	browsers       []*pooledBrowser
	poolSize       int
	maxTabs        int
	idleTimeout    time.Duration
	acquireTimeout time.Duration
	opts           []chromedp.ExecAllocatorOption
	rootCtx        context.Context
	rootCancel     context.CancelFunc
	stopped        bool
	creating       int
	lastActivity   time.Time
	stopCh         chan struct{}
	notifyCh       chan struct{}
	wg             sync.WaitGroup
}

type PoolConfig struct {
	Size           int
	MaxTabs        int
	IdleTimeout    time.Duration
	AcquireTimeout time.Duration
}

func NewBrowserPool(cfg PoolConfig, opts []chromedp.ExecAllocatorOption) *BrowserPool {
	if cfg.Size <= 0 {
		cfg.Size = DefaultPoolSize
	}
	if cfg.Size > MaxPoolSize {
		cfg.Size = MaxPoolSize
	}
	if cfg.MaxTabs <= 0 {
		cfg.MaxTabs = 10
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = PoolIdleTimeout
	}

	acquireTimeout := cfg.AcquireTimeout
	if acquireTimeout <= 0 {
		acquireTimeout = 60 * time.Second
	}

	optsCopy := make([]chromedp.ExecAllocatorOption, len(opts))
	copy(optsCopy, opts)

	rootCtx, rootCancel := context.WithCancel(context.Background())
	p := &BrowserPool{
		browsers:       make([]*pooledBrowser, 0, cfg.Size),
		poolSize:       cfg.Size,
		maxTabs:        cfg.MaxTabs,
		idleTimeout:    cfg.IdleTimeout,
		acquireTimeout: acquireTimeout,
		opts:           optsCopy,
		rootCtx:        rootCtx,
		rootCancel:     rootCancel,
		lastActivity:   time.Now(),
		stopCh:         make(chan struct{}),
		notifyCh:       make(chan struct{}, 1),
	}

	p.wg.Add(1)
	go p.cleanupLoop()

	return p
}

func (p *BrowserPool) Acquire(ctx context.Context) (browserCtx context.Context, release func(), err error) {
	if ctx == nil {
		ctx = context.Background()
	}

	deadline := time.Now().Add(p.acquireTimeout)
	for {
		p.mu.Lock()
		if p.stopped {
			p.mu.Unlock()
			return nil, nil, fmt.Errorf(errPoolStopped)
		}

		if b := p.acquireReusableBrowserLocked(); b != nil {
			allocCtx := b.allocCtx
			p.mu.Unlock()
			return p.newTabContext(b, allocCtx)
		}

		canCreate := len(p.browsers)+p.creating < p.poolSize
		if canCreate {
			p.creating++
		}
		p.mu.Unlock()

		if canCreate {
			b, err := p.createBrowser(ctx)
			p.mu.Lock()
			p.creating--
			if err != nil {
				p.signalAvailabilityLocked()
				p.mu.Unlock()
				return nil, nil, fmt.Errorf("create pooled browser: %w", err)
			}
			if p.stopped {
				p.mu.Unlock()
				b.allocCancel()
				return nil, nil, fmt.Errorf(errPoolStopped)
			}
			b.inUse++
			b.lastUsed = time.Now()
			p.browsers = append(p.browsers, b)
			allocCtx := b.allocCtx
			p.mu.Unlock()
			return p.newTabContext(b, allocCtx)
		}

		if err := p.waitForSlot(ctx, deadline); err != nil {
			return nil, nil, err
		}
	}
}

// waitForSlot blocks until a browser slot may be available, the pool is stopped,
// the context is done, or the deadline expires.
func (p *BrowserPool) waitForSlot(ctx context.Context, deadline time.Time) error {
	waitTimeout := time.Until(deadline)
	if waitTimeout <= 0 {
		return fmt.Errorf("browser pool acquire: timeout after %s", p.acquireTimeout)
	}
	if d, ok := ctx.Deadline(); ok {
		if untilDeadline := time.Until(d); untilDeadline <= 0 {
			return fmt.Errorf("browser pool acquire: context deadline exceeded")
		} else if untilDeadline < waitTimeout {
			waitTimeout = untilDeadline
		}
	}

	timer := time.NewTimer(waitTimeout)
	select {
	case <-ctx.Done():
		timer.Stop()
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("browser pool acquire: context deadline exceeded")
		}
		return fmt.Errorf("browser pool acquire: %w", ctx.Err())
	case <-p.stopCh:
		timer.Stop()
		return fmt.Errorf(errPoolStopped)
	case <-p.notifyCh:
		timer.Stop()
		return nil
	case <-timer.C:
		return fmt.Errorf("browser pool acquire: timeout after %s", p.acquireTimeout)
	}
}

func (p *BrowserPool) acquireReusableBrowserLocked() *pooledBrowser {
	p.dropDeadBrowsersLocked()
	var chosen *pooledBrowser
	for _, b := range p.browsers {
		if b.inUse >= b.maxTabs {
			continue
		}
		if chosen == nil || b.inUse < chosen.inUse || (b.inUse == chosen.inUse && b.lastUsed.Before(chosen.lastUsed)) {
			chosen = b
		}
	}
	if chosen != nil {
		chosen.inUse++
		chosen.lastUsed = time.Now()
		p.lastActivity = chosen.lastUsed
	}
	return chosen
}

func (p *BrowserPool) IdleEmptyDuration() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.browsers) > 0 || p.creating > 0 {
		return 0
	}
	return time.Since(p.lastActivity)
}

func (p *BrowserPool) TouchActivity() {
	p.mu.Lock()
	p.lastActivity = time.Now()
	p.mu.Unlock()
}

func (b *pooledBrowser) isDead() bool {
	return contextDone(b.allocCtx) || contextDone(b.browserCtx)
}

func contextDone(ctx context.Context) bool {
	return ctx != nil && ctx.Err() != nil
}

func (p *BrowserPool) dropDeadBrowsersLocked() {
	alive := p.browsers[:0]
	removed := false
	for _, b := range p.browsers {
		if b.isDead() {
			if b.allocCancel != nil {
				b.allocCancel()
			}
			removed = true
			continue
		}
		alive = append(alive, b)
	}
	clear(p.browsers[len(alive):])
	p.browsers = alive
	if removed {
		p.signalAvailabilityLocked()
	}
}

func (p *BrowserPool) signalAvailabilityLocked() {
	select {
	case p.notifyCh <- struct{}{}:
	default:
	}
}

func (p *BrowserPool) newTabContext(b *pooledBrowser, _ context.Context) (context.Context, func(), error) {
	// Create a new tab (target) within the existing browser by using browserCtx
	// as the parent. chromedp.NewContext opens a new blank tab in the same browser
	// process. WithNewBrowserContext would create a separate browser profile and
	// requires a different initialization path — avoid it here.
	tabCtx, tabCancel := chromedp.NewContext(b.browserCtx)
	release := func() {
		tabCancel()
		p.mu.Lock()
		if b.inUse > 0 {
			b.inUse--
		}
		now := time.Now()
		b.lastUsed = now
		p.lastActivity = now
		p.signalAvailabilityLocked()
		p.mu.Unlock()
	}
	return tabCtx, release, nil
}

func (p *BrowserPool) createBrowser(ctx context.Context) (*pooledBrowser, error) {
	lifeCtx, lifeCancel := context.WithCancel(p.rootCtx)
	allocCtx, execCancel := chromedp.NewExecAllocator(lifeCtx, withAutomationFlags(p.opts)...)
	allocCancel := func() {
		execCancel()
		lifeCancel()
	}

	// browserCtx is the root browser context; its cancel must NOT be called
	// while the pool entry is alive — cancelling it would kill the browser.
	// It is cancelled via allocCancel (which cancels the whole allocator tree)
	// when the pooled browser is evicted or the pool is stopped.
	browserCtx, _ := newBrowserContext(allocCtx)
	stopWatchingCaller := context.AfterFunc(ctx, lifeCancel)
	runErr := warmBrowserContext(ctx, browserCtx)
	if !stopWatchingCaller() {
		allocCancel()
		return nil, fmt.Errorf("warm up pooled browser: %w", context.Cause(ctx))
	}
	if runErr != nil {
		allocCancel()
		return nil, fmt.Errorf("warm up pooled browser: %w", runErr)
	}

	now := time.Now()
	return &pooledBrowser{
		allocCtx:    allocCtx,
		allocCancel: allocCancel,
		browserCtx:  browserCtx,
		lastUsed:    now,
		maxTabs:     p.maxTabs,
	}, nil
}

func (p *BrowserPool) cleanupLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(PoolCleanupPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
			p.evictIdle()
		}
	}
}

func (p *BrowserPool) evictIdle() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.dropDeadBrowsersLocked()
	now := time.Now()
	active := make([]*pooledBrowser, 0, len(p.browsers))
	for _, b := range p.browsers {
		if b.inUse == 0 && now.Sub(b.lastUsed) > p.idleTimeout {
			// Cancel the allocator context to gracefully shut down the browser,
			// allowing Chrome to save state and exit cleanly.
			b.allocCancel()
		} else {
			active = append(active, b)
		}
	}
	p.browsers = active
}

func (p *BrowserPool) Stop() {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.stopped = true

	for _, b := range p.browsers {
		b.allocCancel()
	}
	p.browsers = nil
	if p.rootCancel != nil {
		p.rootCancel()
	}
	p.signalAvailabilityLocked()
	p.mu.Unlock()

	close(p.stopCh)
	p.wg.Wait()
}

func (p *BrowserPool) stats() PoolStats {
	p.mu.Lock()
	defer p.mu.Unlock()

	s := PoolStats{
		TotalBrowsers: len(p.browsers),
		MaxBrowsers:   p.poolSize,
	}
	for _, b := range p.browsers {
		s.ActiveTabs += b.inUse
		if b.inUse == 0 {
			s.IdleBrowsers++
		}
	}
	return s
}

func (p *BrowserPool) Stats() PoolStats {
	return p.stats()
}

type PoolStats struct {
	TotalBrowsers int `json:"totalBrowsers"`
	MaxBrowsers   int `json:"maxBrowsers"`
	ActiveTabs    int `json:"activeTabs"`
	IdleBrowsers  int `json:"idleBrowsers"`
}
