package localproxy

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"flowpilot/internal/models"
)

type endpointEntry struct {
	key           string
	upstream      models.ProxyConfig
	localUsername string
	localPassword string
	active        int
	lastUsed      time.Time
	stopping      bool
}

// Manager multiplexes arbitrarily many upstream HTTP/HTTPS/SOCKS5/SOCKS5H proxies
// through a single local authenticated SOCKS5 listener, keeping OS socket and
// goroutine usage O(1) regardless of proxy pool size.
type Manager struct {
	mu                sync.Mutex
	listener          net.Listener
	listenerAddr      string
	endpoints         map[string]*endpointEntry
	byUser            map[string]*endpointEntry
	idleTimeout       time.Duration
	stopCh            chan struct{}
	stopOnce          sync.Once
	stopped           bool
	wg                sync.WaitGroup
	activeConns       atomic.Int64
	totalConns        atomic.Int64
	bytesRelayed      atomic.Int64
	endpointCreations int64
	endpointReuses    int64
	authFailures      int64
	upstreamFailures  int64
	lastError         string
}

func NewManager(idleTimeout time.Duration) *Manager {
	if idleTimeout <= 0 {
		idleTimeout = 5 * time.Minute
	}
	m := &Manager{
		endpoints:   make(map[string]*endpointEntry),
		byUser:      make(map[string]*endpointEntry),
		idleTimeout: idleTimeout,
		stopCh:      make(chan struct{}),
	}
	m.wg.Add(1)
	go m.reaper()
	return m
}

func upstreamKey(cfg models.ProxyConfig) string {
	proto := cfg.Protocol
	if proto == "" {
		proto = models.ProxyHTTP
	}
	return strings.Join([]string{string(proto), cfg.Server, cfg.Username, cfg.Password}, "|")
}

func (m *Manager) ensureListenerLocked() (string, error) {
	if m.stopped {
		return "", fmt.Errorf("local proxy manager stopped")
	}
	if m.listener != nil {
		return m.listenerAddr, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listen local proxy: %w", err)
	}
	m.listener = ln
	m.listenerAddr = ln.Addr().String()
	m.wg.Add(1)
	go m.serve(ln)
	return m.listenerAddr, nil
}

func (m *Manager) Endpoint(cfg models.ProxyConfig) (models.ProxyConfig, error) {
	if strings.TrimSpace(cfg.Server) == "" {
		return cfg, nil
	}
	key := upstreamKey(cfg)

	m.mu.Lock()
	addr, err := m.ensureListenerLocked()
	if err != nil {
		m.mu.Unlock()
		return models.ProxyConfig{}, err
	}
	if entry, ok := m.endpoints[key]; ok && !entry.stopping {
		entry.lastUsed = time.Now()
		m.endpointReuses++
		local := models.ProxyConfig{
			Server:   addr,
			Protocol: models.ProxySOCKS5,
			Username: entry.localUsername,
			Password: entry.localPassword,
		}
		m.mu.Unlock()
		return local, nil
	}
	m.mu.Unlock()

	localUser, err := randomCredential("fp")
	if err != nil {
		return models.ProxyConfig{}, fmt.Errorf("generate local proxy username: %w", err)
	}
	localPass, err := randomCredential("tok")
	if err != nil {
		return models.ProxyConfig{}, fmt.Errorf("generate local proxy password: %w", err)
	}
	entry := &endpointEntry{
		key:           key,
		upstream:      cfg,
		localUsername: localUser,
		localPassword: localPass,
		lastUsed:      time.Now(),
	}

	m.mu.Lock()
	addr, err = m.ensureListenerLocked()
	if err != nil {
		m.mu.Unlock()
		return models.ProxyConfig{}, err
	}
	if existing, ok := m.endpoints[key]; ok && !existing.stopping {
		existing.lastUsed = time.Now()
		m.endpointReuses++
		local := models.ProxyConfig{
			Server:   addr,
			Protocol: models.ProxySOCKS5,
			Username: existing.localUsername,
			Password: existing.localPassword,
		}
		m.mu.Unlock()
		return local, nil
	}
	m.endpoints[key] = entry
	m.byUser[entry.localUsername] = entry
	m.endpointCreations++
	local := models.ProxyConfig{
		Server:   addr,
		Protocol: models.ProxySOCKS5,
		Username: entry.localUsername,
		Password: entry.localPassword,
	}
	m.mu.Unlock()
	return local, nil
}

func randomCredential(prefix string) (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(buf), nil
}

func (m *Manager) serve(ln net.Listener) {
	defer m.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			m.mu.Lock()
			stopping := m.stopped
			m.mu.Unlock()
			if !stopping {
				log.Printf("localproxy: accept error: %v", err)
			}
			return
		}
		m.activeConns.Add(1)
		m.totalConns.Add(1)
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer m.activeConns.Add(-1)
			defer conn.Close()
			if err := handleSOCKS5ClientResolved(conn, m.resolveUpstream, true, &m.bytesRelayed); err != nil {
				if strings.Contains(err.Error(), "invalid socks5 credentials") || strings.Contains(err.Error(), "no acceptable socks5 auth method") {
					m.RecordAuthFailure(err)
				} else if strings.Contains(err.Error(), "upstream") || strings.Contains(err.Error(), "dial") || strings.Contains(err.Error(), "connect") {
					m.RecordUpstreamFailure(err)
				}
			}
		}()
	}
}

func (m *Manager) resolveUpstream(user, pass string) (models.ProxyConfig, bool, func()) {
	m.mu.Lock()
	entry, ok := m.byUser[user]
	if !ok || entry.stopping {
		m.mu.Unlock()
		return models.ProxyConfig{}, false, nil
	}
	if subtle.ConstantTimeCompare([]byte(pass), []byte(entry.localPassword)) != 1 {
		m.mu.Unlock()
		return models.ProxyConfig{}, false, nil
	}
	entry.active++
	entry.lastUsed = time.Now()
	upstream := entry.upstream
	m.mu.Unlock()

	release := func() {
		m.mu.Lock()
		if entry.active > 0 {
			entry.active--
		}
		entry.lastUsed = time.Now()
		m.mu.Unlock()
	}
	return upstream, true, release
}

func (m *Manager) reaper() {
	defer m.wg.Done()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.pruneIdle()
		case <-m.stopCh:
			return
		}
	}
}

func (m *Manager) pruneIdle() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for key, entry := range m.endpoints {
		if entry.stopping || entry.active > 0 {
			continue
		}
		if now.Sub(entry.lastUsed) < m.idleTimeout {
			continue
		}
		entry.stopping = true
		delete(m.byUser, entry.localUsername)
		delete(m.endpoints, key)
	}
}

func (m *Manager) Stop() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
		m.mu.Lock()
		m.stopped = true
		ln := m.listener
		m.listener = nil
		for key, entry := range m.endpoints {
			entry.stopping = true
			delete(m.byUser, entry.localUsername)
			delete(m.endpoints, key)
		}
		m.mu.Unlock()
		if ln != nil {
			_ = ln.Close()
		}
		m.wg.Wait()
	})
}

func (m *Manager) EndpointStatsByProxy(proxies []models.Proxy) map[string]int {
	stats := make(map[string]int, len(proxies))
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range proxies {
		if entry, ok := m.endpoints[upstreamKey(p.ToProxyConfig())]; ok && !entry.stopping {
			stats[p.ID] = entry.active
		}
	}
	return stats
}

func (m *Manager) RecordAuthFailure(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.authFailures++
	if err != nil {
		m.lastError = err.Error()
	}
}

func (m *Manager) RecordUpstreamFailure(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.upstreamFailures++
	if err != nil {
		m.lastError = err.Error()
	}
}

func (m *Manager) Stats() models.LocalProxyGatewayStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return models.LocalProxyGatewayStats{
		ActiveEndpoints:   len(m.endpoints),
		ActiveConnections: m.activeConns.Load(),
		TotalConnections:  m.totalConns.Load(),
		BytesRelayed:      m.bytesRelayed.Load(),
		ListenerAddr:      m.listenerAddr,
		Multiplexed:       true,
		EndpointCreations: m.endpointCreations,
		EndpointReuses:    m.endpointReuses,
		AuthFailures:      m.authFailures,
		UpstreamFailures:  m.upstreamFailures,
		LastError:         m.lastError,
	}
}

func (m *Manager) EndpointAddr(cfg models.ProxyConfig) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry, ok := m.endpoints[upstreamKey(cfg)]; ok && !entry.stopping {
		return m.listenerAddr
	}
	return ""
}
