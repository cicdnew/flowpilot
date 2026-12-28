# Scalability Plan: Verification Status

Checked against `docs/PLANS/01-scalability.md` on 2026-12-19 (Go 1.26, `go build -tags=dev ./...` passes).

| Bottleneck | Planned fix | Verified state | Evidence |
|---|---|---|---|
| B1 O(n) heap cancellation | `heapIndex map[string]int` | **Done, different shape**: O(1) `heapSet map[string]*heapItem` (ID → item) plus lazy cancel flags, no linear scan | `internal/queue/queue.go:81`, `:263`, `:480`; test `TestCancelCostDoesNotGrowLinearlyWithQueueDepth` in `internal/queue/scalability_test.go:87` |
| B2 Unbounded `ListTasks()` | Deprecate for paginated | **Partial**: paginated API exists (`ListTasksPaginated`) but `app_tasks.go:111` still calls `a.db.ListTasks(a.ctx)` | `grep ListTasks internal/database/db_tasks.go app_tasks.go` |
| B3 Full-scan `GetTaskStats()` | Materialized stats cache | **Not verified as fixed** | `internal/database/db_tasks.go` |
| B4 Single SQLite write conn | Tune WAL/batching/backpressure | **By design**: one shared pool (`SetMaxOpenConns(1)`) to avoid lock contention, WAL + busy_timeout 5000 + synchronous=NORMAL; persistence batching + backpressure metrics exist | `internal/database/sqlite.go:53`, `:118-120`; `queue.persistenceCh` + `Metrics().PersistenceBackpressure` (`queue.go:718-721`) |
| B5 Chrome pool cap 100 | Tabs + lazy creation + eviction | **Done**: `MaxPoolSize=200`, `MaxTabs` multiplexing, lazy `createBrowser`, idle eviction (`evictIdle`, `cleanupLoop`) | `internal/browser/pool.go:15`, `:59`, `:117`, `:309-343` |
| B6 Frontend renders all rows | Virtual scrolling | **Done**: windowed rendering | `frontend/src/components/TaskTable.svelte:12` (`computeVirtualWindow`), `frontend/src/lib/virtual-window.ts` |
| B7 Serial stale recovery | Use `BatchUpdateTaskStatus()` | **Done**: single batched state-change flush | `Queue.RecoverStaleTasks` builds `[]TaskStateChange` and calls `enqueueTaskStateChanges` (`internal/queue/queue.go:740-760`) |

## "Overkill for old versions": backward-compatibility audit (verified 2026-12-19)

### Version floors (evidence: `go.mod`, dependency `go.mod`s in the module cache, CI config)
| Requirement | Floor | Evidence |
|---|---|---|
| Go toolchain | **1.26** (hard) | `go.mod: go 1.26.0`; wails v2.17.1 `go.mod` says `go 1.26.0` |
| Wails v2 | 2.17.1 | `go.mod:14` |
| Node (frontend) | **22** in CI; Vite 8 engines `^20.19.0 \|\| >=22.12.0` | `.github/workflows/ci.yml` (`node-version: '22'`), `frontend/node_modules/vite/package.json` |
| Linux system libs | GTK3 + WebKit2GTK **4.1** | CI installs `libgtk-3-dev libwebkit2gtk-4.1-dev`; host has `libwebkit2gtk-4.1-dev 2.52.6` |
| Chrome | any recent Chrome/Chromium (CDP) | `internal/browser/` uses chromedp only; no version check in code |

**Old-toolchain test (Go 1.24):**
```
$ GOTOOLCHAIN=go1.24.0 go build -tags=dev ./...
go: go.mod requires go >= 1.26.0 (running go 1.24.0; GOTOOLCHAIN=go1.24.0)
exit: 1
# same command in a copy with `go 1.24.0` in go.mod:
go: github.com/wailsapp/wails/v2@v2.17.1 requires go >= 1.26.0 (running go 1.24.0; GOTOOLCHAIN=go1.24.0)
exit: 1
```
So dropping the toolchain floor alone is not enough: Wails v2.17.1 itself requires Go 1.26. The code uses no `go`/`toolchain` directive beyond that and no new-stdlib-only imports found in a scan (no `encoding/json/v2`, `synctest`, `os/root`, `unique`, `weak` outside tests).

### Deliberately "overkill" choices that are actually old-hardware friendly (keep)
- **Launch pacing**: `browserLaunchSem` caps concurrent Chrome cold starts at 2–4 based on `NumCPU()` (`internal/browser/interactions.go:31-40`), with a 90s CDP dial timeout. This is exactly the protection old/low-core machines need.
- **Conservative defaults**: `BrowserMaxTabs=1`, `BrowserPoolSize=100` with lazy creation and idle eviction (`internal/browser/pool.go`). Low-RAM machines never run more Chrome than needed.
- **Single shared SQLite connection** (`internal/database/sqlite.go:53`): serializes to avoid lock contention; WAL + `synchronous=NORMAL` + `busy_timeout=5000` (`:118-120`). `mmap_size=268435456` (`:122`) is the one setting old 32-bit/low-RAM systems might need lowered, but it is virtual memory, not RSS.
- **Reservation-based proxy leases** (`internal/proxy/manager.go`): oneshot release prevents leaked slots; cheap on old hardware.

### Conclusion
There is no dead weight to trim for old versions: the floors are Go 1.26 (imposed by Wails v2.17.1) and Node 22 (imposed by Vite 8), and the scaling machinery degrades gracefully on small machines thanks to launch pacing, lazy pool creation, and conservative defaults.

## Runtime scaling knobs (all live-tunable via `UpdateRuntimeConfig`)

- `QueueConcurrency` (default 200, max 500): dynamic worker target, `Queue.SetMaxConcurrency` grows the pool on demand and idle workers retire (`liveWorkers > targetWorkers`).
- `ProxyConcurrency` (default 80): caps concurrently proxied tasks.
- `BrowserPoolSize` (default 100, max 200) / `BrowserMaxTabs` (default 1, max 100): pool rebuilt live on change.
- `ProcessPerTask`, `UniqueProxyPerProcess`: isolation modes.
- Config hot-reload (`watchConfig`, 30s mtime poll) applies proxy/health-check settings without restart; queue/pool size changes need restart unless set via the runtime config API.
