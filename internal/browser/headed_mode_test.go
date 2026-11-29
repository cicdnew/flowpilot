package browser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"flowpilot/internal/models"

	"github.com/chromedp/chromedp"
)

func newRecordingFakeChrome(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	logDir := filepath.Join(dir, "invocations")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	execPath := filepath.Join(dir, "fake-chrome")
	script := fmt.Sprintf("#!/bin/sh\nout=$(mktemp %q)\nprintf '%%s\\n' \"$@\" > \"$out\"\nexit 1\n", filepath.Join(logDir, "run.XXXXXX"))
	if err := os.WriteFile(execPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return execPath, logDir
}

func readChromeInvocations(t *testing.T, logDir string) [][]string {
	t.Helper()
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	calls := make([][]string, 0, len(entries))
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(logDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		calls = append(calls, lines)
	}
	return calls
}

func hasFlagPrefix(args []string, prefix string) bool {
	for _, arg := range args {
		if arg == prefix || strings.HasPrefix(arg, prefix+"=") {
			return true
		}
	}
	return false
}

func assertHeadedChromeFlags(t *testing.T, args []string) {
	t.Helper()
	for _, forbidden := range []string{"--headless", "--hide-scrollbars", "--mute-audio"} {
		if hasFlagPrefix(args, forbidden) {
			t.Fatalf("headed chrome launched with unexpected flag %s (args=%v)", forbidden, args)
		}
	}
	if !hasFlagPrefix(args, "--disable-back-forward-cache") {
		t.Fatalf("missing automation flag --disable-back-forward-cache in %v", args)
	}
}

func TestRunTaskPooledAlwaysHeaded20Runs(t *testing.T) {
	fakeChrome, logDir := newRecordingFakeChrome(t)
	r, err := NewRunner(t.TempDir())
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	opts := append(HeadedAllocatorOptions(), chromedp.ExecPath(fakeChrome))
	base := NewBrowserPool(PoolConfig{Size: 1, MaxTabs: 1}, opts)
	defer base.Stop()
	r.SetPool(base)
	defer r.StopProxyPools()

	for i := 0; i < 20; i++ {
		before := len(readChromeInvocations(t, logDir))
		_, _ = r.RunTask(context.Background(), models.Task{ID: fmt.Sprintf("seq-%d", i+1)})
		after := readChromeInvocations(t, logDir)
		if len(after) != before+1 {
			t.Fatalf("run %d: expected 1 Chrome launch, got %d total", i+1, len(after))
		}
		assertHeadedChromeFlags(t, after[len(after)-1])
	}

	if proxyMetrics := r.ProxyPoolMetrics(); proxyMetrics.Pools != 0 {
		t.Fatalf("direct runs created %d proxy pools, want 0", proxyMetrics.Pools)
	}
}

func TestRunTaskProxiedSingleHeadedPoolReuse(t *testing.T) {
	fakeChrome, logDir := newRecordingFakeChrome(t)
	r, err := NewRunner(t.TempDir())
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	opts := append(HeadedAllocatorOptions(), chromedp.ExecPath(fakeChrome))
	base := NewBrowserPool(PoolConfig{Size: 1, MaxTabs: 1}, opts)
	defer base.Stop()
	r.SetPool(base)
	defer r.StopProxyPools()

	proxy := models.ProxyConfig{Protocol: models.ProxySOCKS5, Server: "127.0.0.1:9001"}
	for i := 0; i < 10; i++ {
		before := len(readChromeInvocations(t, logDir))
		_, _ = r.RunTask(context.Background(), models.Task{
			ID:    fmt.Sprintf("proxy-%d", i+1),
			Proxy: proxy,
		})
		after := readChromeInvocations(t, logDir)
		if len(after) != before+1 {
			t.Fatalf("run %d: expected Chrome launch", i+1)
		}
		latest := after[len(after)-1]
		if !slices.Contains(latest, "--proxy-server=socks5://127.0.0.1:9001") {
			t.Fatalf("run %d: missing --proxy-server flag in %v", i+1, latest)
		}
		assertHeadedChromeFlags(t, latest)
	}

	if proxyMetrics := r.ProxyPoolMetrics(); proxyMetrics.Pools != 1 {
		t.Fatalf("ProxyPoolMetrics.Pools = %d, want 1 single headed pool per proxy", proxyMetrics.Pools)
	}
	r.StopProxyPools()
	if proxyMetrics := r.ProxyPoolMetrics(); proxyMetrics.Pools != 0 {
		t.Fatalf("ProxyPoolMetrics.Pools after StopProxyPools = %d, want 0", proxyMetrics.Pools)
	}
}

func TestRunTaskConcurrent50RunsAlwaysHeaded(t *testing.T) {
	fakeChrome, logDir := newRecordingFakeChrome(t)
	r, err := NewRunner(t.TempDir())
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	opts := append(HeadedAllocatorOptions(), chromedp.ExecPath(fakeChrome))
	base := NewBrowserPool(PoolConfig{Size: 10, MaxTabs: 1}, opts)
	defer base.Stop()
	r.SetPool(base)
	defer r.StopProxyPools()

	var wg sync.WaitGroup
	for g := 0; g < 10; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				_, _ = r.RunTask(context.Background(), models.Task{ID: fmt.Sprintf("conc-%d-%d", gid, i)})
			}
		}(g)
	}
	wg.Wait()

	calls := readChromeInvocations(t, logDir)
	if len(calls) != 50 {
		t.Fatalf("launches = %d, want 50", len(calls))
	}
	for _, args := range calls {
		assertHeadedChromeFlags(t, args)
	}
}

func TestUnpooledAllocatorHeadedByDefaultAndHeadlessForAgent(t *testing.T) {
	for _, tc := range []struct {
		name     string
		headless bool
	}{
		{name: "default headed", headless: false},
		{name: "process headless", headless: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeChrome, logDir := newRecordingFakeChrome(t)
			r, err := NewRunner(t.TempDir())
			if err != nil {
				t.Fatalf("NewRunner: %v", err)
			}
			r.SetHeadless(tc.headless)

			opts := append(DefaultAllocatorOptions(r.IsHeadless()), chromedp.ExecPath(fakeChrome))
			allocCtx, cancel := chromedp.NewExecAllocator(context.Background(), withAutomationFlags(opts)...)
			defer cancel()
			browserCtx, bCancel := chromedp.NewContext(allocCtx)
			defer bCancel()
			_ = chromedp.Run(browserCtx)

			calls := readChromeInvocations(t, logDir)
			if len(calls) != 1 {
				t.Fatalf("launches = %d, want 1", len(calls))
			}
			args := calls[0]
			if tc.headless {
				if !hasFlagPrefix(args, "--headless") {
					t.Fatalf("expected --headless flag in server mode, got %v", args)
				}
			} else {
				assertHeadedChromeFlags(t, args)
			}
		})
	}
}

func BenchmarkHeadedDirectPoolLookup(b *testing.B) {
	r, err := NewRunner(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	base := NewBrowserPool(PoolConfig{Size: 1, MaxTabs: 1}, nil)
	defer base.Stop()
	r.SetPool(base)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if r.getPoolForProxy(models.ProxyConfig{}) == nil {
			b.Fatal("expected non-nil base pool")
		}
	}
}
