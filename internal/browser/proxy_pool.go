package browser

import (
	"crypto/sha256"
	"fmt"

	"flowpilot/internal/models"

	"github.com/chromedp/chromedp"
)

func (p *BrowserPool) Config() PoolConfig {
	return PoolConfig{
		Size:           p.poolSize,
		MaxTabs:        p.maxTabs,
		IdleTimeout:    p.idleTimeout,
		AcquireTimeout: p.acquireTimeout,
	}
}

func (p *BrowserPool) Options() []chromedp.ExecAllocatorOption {
	opts := make([]chromedp.ExecAllocatorOption, len(p.opts))
	copy(opts, p.opts)
	return opts
}

func proxyPoolKey(proxyConfig models.ProxyConfig) string {
	base := string(proxyConfig.Protocol) + "://" + proxyConfig.Server
	if proxyConfig.Username == "" && proxyConfig.Password == "" {
		return base
	}
	sum := sha256.Sum256([]byte(proxyConfig.Username + "\x00" + proxyConfig.Password))
	return fmt.Sprintf("%s#%x", base, sum[:6])
}

func (r *Runner) getPoolForProxy(proxyConfig models.ProxyConfig) *BrowserPool {
	r.mu.Lock()
	basePool := r.pool
	if basePool == nil {
		r.mu.Unlock()
		return nil
	}
	if proxyConfig.Server == "" {
		r.mu.Unlock()
		return basePool
	}
	if r.proxyPools == nil {
		r.proxyPools = make(map[string]*BrowserPool)
	}
	key := proxyPoolKey(proxyConfig)
	if pool := r.proxyPools[key]; pool != nil {
		pool.TouchActivity()
		r.mu.Unlock()
		return pool
	}
	evicted := make([]*BrowserPool, 0)
	for existingKey, existingPool := range r.proxyPools {
		if existingPool.IdleEmptyDuration() > existingPool.Config().IdleTimeout {
			evicted = append(evicted, existingPool)
			delete(r.proxyPools, existingKey)
		}
	}
	cfg := basePool.Config()
	opts := basePool.Options()
	opts = append(opts, chromedp.ProxyServer(formatProxyAddress(proxyConfig)))
	pool := NewBrowserPool(cfg, opts)
	r.proxyPools[key] = pool
	r.mu.Unlock()
	for _, oldPool := range evicted {
		oldPool.Stop()
	}
	return pool
}

func formatProxyAddress(proxyConfig models.ProxyConfig) string {
	proto := proxyConfig.Protocol
	if proto == models.ProxySOCKS5H {
		// Chromium resolves DNS remotely for socks5:// and rejects socks5h:// on some builds.
		proto = models.ProxySOCKS5
	}
	if proto != "" && proto != models.ProxyHTTP {
		return string(proto) + "://" + proxyConfig.Server
	}
	return proxyConfig.Server
}

func (r *Runner) stopProxyPools() {
	r.mu.Lock()
	pools := make([]*BrowserPool, 0, len(r.proxyPools))
	for _, pool := range r.proxyPools {
		pools = append(pools, pool)
	}
	r.proxyPools = make(map[string]*BrowserPool)
	r.mu.Unlock()
	for _, pool := range pools {
		pool.Stop()
	}
}

type ProxyPoolMetrics struct {
	Pools            int `json:"pools"`
	TotalBrowsers    int `json:"totalBrowsers"`
	MaxBrowsers      int `json:"maxBrowsers"`
	ActiveTabs       int `json:"activeTabs"`
	IdleBrowsers     int `json:"idleBrowsers"`
	IsolatedBrowsers int `json:"isolatedBrowsers"`
}

func (r *Runner) ProxyPoolMetrics() ProxyPoolMetrics {
	r.mu.Lock()
	pools := make([]*BrowserPool, 0, len(r.proxyPools))
	for _, pool := range r.proxyPools {
		pools = append(pools, pool)
	}
	r.mu.Unlock()

	metrics := ProxyPoolMetrics{
		Pools:            len(pools),
		IsolatedBrowsers: int(r.activeIsolated.Load()),
	}
	for _, pool := range pools {
		stats := pool.Stats()
		metrics.TotalBrowsers += stats.TotalBrowsers
		metrics.MaxBrowsers += stats.MaxBrowsers
		metrics.ActiveTabs += stats.ActiveTabs
		metrics.IdleBrowsers += stats.IdleBrowsers
	}
	return metrics
}

func (r *Runner) StopProxyPools() {
	r.stopProxyPools()
}
