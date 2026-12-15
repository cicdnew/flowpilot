package browser

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flowpilot/internal/models"

	"github.com/chromedp/chromedp"
)

func TestProxyPoolKeySeparatesCredentials(t *testing.T) {
	k1 := proxyPoolKey(models.ProxyConfig{Protocol: models.ProxyHTTP, Server: "127.0.0.1:8000", Username: "sess-a", Password: "secret"})
	k2 := proxyPoolKey(models.ProxyConfig{Protocol: models.ProxyHTTP, Server: "127.0.0.1:8000", Username: "sess-b", Password: "secret"})
	kPlain := proxyPoolKey(models.ProxyConfig{Protocol: models.ProxyHTTP, Server: "127.0.0.1:8000"})

	if k1 == k2 {
		t.Fatalf("expected distinct pool keys for different credentials, got %q == %q", k1, k2)
	}
	if k1 == kPlain || k2 == kPlain {
		t.Fatalf("expected credentialed keys to differ from plain key %q", kPlain)
	}
	if kPlain != "http://127.0.0.1:8000" {
		t.Fatalf("unexpected plain key: %q", kPlain)
	}
}

func TestRunTaskIsolated20ParallelProcesses(t *testing.T) {
	fakeChrome, logDir := newRecordingFakeChrome(t)
	r, err := NewRunner(t.TempDir())
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	r.SetProcessPerTask(true)
	opts := append(HeadedAllocatorOptions(), chromedp.ExecPath(fakeChrome))
	// Intentionally configure MaxTabs=20 to prove ProcessPerTask forces 20 separate Chrome processes.
	base := NewBrowserPool(PoolConfig{Size: 20, MaxTabs: 20}, opts)
	defer base.Stop()
	r.SetPool(base)
	defer r.StopProxyPools()

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, _ = r.RunTask(context.Background(), models.Task{
				ID:    fmt.Sprintf("isolated-%d", idx),
				Proxy: models.ProxyConfig{Protocol: models.ProxyHTTP, Server: fmt.Sprintf("127.0.0.1:%d", 19000+idx)},
			})
		}(i)
	}
	wg.Wait()

	calls := readChromeInvocations(t, logDir)
	if len(calls) != 20 {
		t.Fatalf("expected 20 distinct Chrome OS process launches, got %d", len(calls))
	}
	if r.ActiveIsolatedBrowsers() != 0 {
		t.Fatalf("expected 0 lingering active isolated browsers, got %d", r.ActiveIsolatedBrowsers())
	}
	if metrics := r.ProxyPoolMetrics(); metrics.Pools != 0 {
		t.Fatalf("expected 0 leaked persistent proxyPools in isolated mode, got %d", metrics.Pools)
	}
}

func startTestHTTPProxy(t *testing.T, targetHostPort string) (string, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method == http.MethodConnect {
			dest, err := net.DialTimeout("tcp", targetHostPort, 5*time.Second)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				_ = dest.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			clientConn, _, err := hijacker.Hijack()
			if err != nil {
				_ = dest.Close()
				return
			}
			_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			go func() {
				defer dest.Close()
				defer clientConn.Close()
				_, _ = io.Copy(dest, clientConn)
			}()
			go func() {
				defer dest.Close()
				defer clientConn.Close()
				_, _ = io.Copy(clientConn, dest)
			}()
			return
		}
		targetURL := *r.URL
		targetURL.Scheme = "http"
		targetURL.Host = targetHostPort
		req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL.String(), r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vv := range resp.Header {
			for _, v := range vv {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String(), &hits
}

func TestRunTask1RealChromeWithProxy(t *testing.T) {
	runRealHeadedProxyBatch(t, 1)
}

func TestRunTask20RealChromeProcessesWith20UniqueProxies(t *testing.T) {
	runRealHeadedProxyBatch(t, 20)
}

func runRealHeadedProxyBatch(t *testing.T, count int) {
	t.Helper()
	requireChrome(t)
	if os.Getenv("DISPLAY") == "" {
		t.Skip("DISPLAY not set; headed-only test requires a graphical display")
	}

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, `<html><body><h1 id="out">%s</h1></body></html>`, r.URL.Path)
	}))
	defer target.Close()
	targetAddr := target.Listener.Addr().String()

	proxyAddrs := make([]string, count)
	proxyHits := make([]*atomic.Int32, count)
	for i := 0; i < count; i++ {
		proxyAddrs[i], proxyHits[i] = startTestHTTPProxy(t, targetAddr)
	}

	r, err := NewRunner(t.TempDir())
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	r.SetHeadless(false)
	r.SetProcessPerTask(true)
	headedOpts := append(HeadedAllocatorOptions(),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("proxy-bypass-list", "<-loopback>"),
	)
	base := NewBrowserPool(PoolConfig{Size: count, MaxTabs: 1}, headedOpts)
	defer base.Stop()
	r.SetPool(base)
	defer r.StopProxyPools()

	results := make([]*models.TaskResult, count)
	errs := make([]error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			pageURL := fmt.Sprintf("http://%s/task-%d", targetAddr, idx)
			task := models.Task{
				ID:              fmt.Sprintf("real-%d-%d", count, idx),
				URL:             pageURL,
				IsolatedBrowser: true,
				Proxy: models.ProxyConfig{
					Protocol: models.ProxyHTTP,
					Server:   proxyAddrs[idx],
				},
				Steps: []models.TaskStep{
					{Action: models.ActionNavigate, Value: pageURL, Timeout: 180000},
					{Action: models.ActionExtract, Selector: "#out", Value: "path"},
				},
			}
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
			defer cancel()
			results[idx], errs[idx] = r.RunTask(ctx, task)
		}(i)
	}
	wg.Wait()

	pids := make(map[int]struct{}, count)
	assignedProxies := make(map[string]struct{}, count)
	for i := 0; i < count; i++ {
		if errs[i] != nil {
			t.Fatalf("task %d failed: %v", i, errs[i])
		}
		res := results[i]
		if res == nil || !res.Success {
			t.Fatalf("task %d unsuccessful: %+v", i, res)
		}
		wantPath := fmt.Sprintf("/task-%d", i)
		if res.ExtractedData["path"] != wantPath {
			t.Fatalf("task %d extracted %q, want %q", i, res.ExtractedData["path"], wantPath)
		}
		if res.BrowserPID <= 0 {
			t.Fatalf("task %d missing positive Chrome OS PID: %d", i, res.BrowserPID)
		}
		pids[res.BrowserPID] = struct{}{}
		assignedProxies[res.AssignedProxy] = struct{}{}
		if got := proxyHits[i].Load(); got == 0 {
			t.Fatalf("proxy %d (%s) handled 0 requests — task bypassed unique proxy", i, proxyAddrs[i])
		}
	}
	if len(pids) != count {
		t.Fatalf("distinct Chrome OS PIDs = %d, want %d", len(pids), count)
	}
	if len(assignedProxies) != count {
		t.Fatalf("distinct assigned proxies = %d, want %d", len(assignedProxies), count)
	}
	if r.ActiveIsolatedBrowsers() != 0 {
		t.Fatalf("expected 0 active isolated browsers after completion, got %d", r.ActiveIsolatedBrowsers())
	}
}
