# FlowPilot — Parallel CDP Chromium (20 Processes × 20 Unique Proxies): Audit, Ranked Architecture & Prompt Pack

> Generated using `/solution-ranker` and `/pro-prompts-enhanced` methodology from a complete codebase audit of FlowPilot (`flowpilot`).

---

## PART 1 — CODEBASE AUDIT & UNWIRED FEATURE INVENTORY

### A. Confirmed Bugs & Bottlenecks Blocking `20 Tasks → 20 Chromium Processes × 20 Unique Proxies`

1. **Browser Pooling Collapses Concurrent Tasks into 1–2 Chrome Processes (`app.go`, `internal/browser/pool.go`)**
   - `DefaultAppConfig()` sets `BrowserPoolSize: 100`, `BrowserMaxTabs: 20` (`app.go:53-54`).
   - `BrowserPool.Acquire` (`internal/browser/pool.go:96-147`) calls `acquireReusableBrowserLocked()` *before* checking `canCreate := len(p.browsers)+p.creating < p.poolSize`.
   - Whenever any live Chrome process has `inUse < maxTabs` (`< 20`), all 20 concurrent direct tasks are routed into **new tabs inside the same single Chrome OS process**, instead of spawning **20 independent Chromium OS processes**.

2. **Shared-Browser Cookie Wiping Corrupts Concurrent Tabs & Missing `--user-data-dir` Isolation (`internal/browser/browser.go`, `internal/browser/pool.go`)**
   - `Runner.RunTask` (`internal/browser/browser.go:372`) calls `ClearCookies(browserCtx)`, which calls `network.ClearBrowserCookies()` — wiping cookies for the **entire Chrome process**, corrupting sibling tasks whenever `MaxTabs > 1`.
   - `BrowserPool.createBrowser` (`internal/browser/pool.go:240-286`) passes `withAutomationFlags(p.opts)` without allocating a distinct ephemeral `chromedp.UserDataDir(...)` per browser process, risking profile-lock / cache / storage contention when 20 Chrome processes launch in parallel.

3. **Proxy-Pool Key Ignores Credentials & `r.proxyPools` Leaks Unbounded Pools (`internal/browser/proxy_pool.go`)**
   - `proxyPoolKey(proxyConfig)` (`internal/browser/proxy_pool.go:24-26`) only computes `string(proxyConfig.Protocol) + "://" + proxyConfig.Server`, completely ignoring `Username` and `Password`. Distinct proxy credentials on the same `host:port` (common with session/sticky proxy gateways) collapse onto the first browser pool and first proxy credentials.
   - `getPoolForProxy` (`internal/browser/proxy_pool.go:28-58`) creates a persistent `BrowserPool` (`Size: 100, MaxTabs: 20`) with background `cleanupLoop()` goroutine for every unique `localproxy` ephemeral port (`127.0.0.1:<port>`) and stores it forever in `r.proxyPools[key]` until shutdown — leaking memory and idle goroutines as unique proxies rotate.

4. **Proxy Reservation Race & Lack of Exclusive 1-Proxy-Per-Process Guarantee (`internal/proxy/manager.go`)**
   - In `ReserveProxyWithFallback` (`internal/proxy/manager.go:214-230`), `selectWithReservations` (`manager.go:427-458`) acquires and releases `m.mu` before `ReserveProxyWithFallback` re-acquires `m.mu` to increment `m.activeReservations[selected.ID]++`. Under 20 concurrent dequeues, multiple goroutines can select and race onto the **same** proxy ID.
   - There is no strict exclusive-lease mode (`activeReservations[p.ID] == 0`): once healthy proxies match load or fallback triggers, proxies with `activeReservations > 0` remain eligible, causing multiple concurrent Chromium processes to share the same exit proxy.
   - `Queue.proxyUsageForItemLocked` (`internal/queue/queue.go:856-860`) only enables `autoProxy` when `item.task.Proxy.Geo != "" || item.task.Proxy.Fallback != ""` — leaving batch/repeat/task items with empty `ProxyConfig{}` running direct unless country routing is specified.
   - `Queue.prepareAutoProxy` / `Queue.runLoop` leaks the proxy `Reservation` if `enqueueTaskStateChange(Running)` fails (`queue.go:917-920`), and never persists the runtime-assigned proxy back onto the task record/audit metadata.
   - Freshly added proxies start as `ProxyStatusUnknown` (`app_proxy.go`) and are excluded until background health checks pass against `HealthCheckURL: "http://chhotu-bin.infy.uk"` (`app.go:57`), with no on-demand health check trigger in App, MCP, or Frontend.
   - `localproxy.socks5.go` `dialViaHTTPConnect` TLS branch lacks a dial timeout, risking hung goroutines during high-concurrency proxy churn.

5. **Missing Persistence, Validation & Transactions (`internal/database/`, `internal/validation/`, `app_tasks.go`)**
   - `tasks` and `schedules` tables and SQL queries (`internal/database/db_tasks.go`, `db_schedules.go`, `sqlite.go`) drop `ProxyConfig.Fallback` (even though `models.ProxyConfig.Fallback` and `proxy_routing_presets.fallback` exist) and lack explicit fields for unique-proxy reservation / process isolation.
   - `ValidateBatchInput` (`internal/validation/validate.go`) does not validate `input.Proxy` / `input.ProxyFallback`.
   - `App.CreateBatch` (`app_tasks.go:237-285`) loops `db.CreateTask` outside a transaction, allowing partial batch writes on validation/DB error.

6. **Partially Wired Subsystems (`internal/batch/`, `internal/repeat/`)**
   - `AdvancedBatchInput` (`internal/batch/batch.go`), `BatchTaskInput` (`app_tasks.go`), `RepeatTaskInput` (`internal/repeat/repeat.go`), `PlayRecordedFlow` (`app_recorder.go`), and `CreateTaskFromFlowParams` (`app_flows.go`) omit unique-proxy pool routing and per-task proxy lists / process isolation toggles.

7. **MCP & Frontend Feature Gaps (`mcp_server.go`, `mcp_tools_more.go`, `frontend/src/`)**
   - **MCP (`mcp_server.go`, `mcp_tools_more.go`)** lacks:
     - `uniqueProxyPerTask` / `isolatedProcess` / batch-level proxy routing / per-task `proxies[]` on `create_batch`, `create_batch_from_flow`, `create_task_from_flow`, `play_flow`, `create_task`.
     - `run_batch` & `wait_for_batch` (launch 10–20 parallel tasks, await completion, return task outcomes + assigned unique proxies + browser process telemetry).
     - `create_repeated_task`, `bulk_add_proxies`, `check_proxies_health`, `list_proxy_country_stats`, `list_proxy_routing_presets`, `create_proxy_routing_preset`, `delete_proxy_routing_preset`, `get_local_proxy_gateway_stats`, `get_runtime_config`, `update_runtime_config`.
   - **Frontend (`frontend/src/`)** lacks:
     - `ObservabilityPanel.svelte` & `lib/observability.ts`: ignores `proxyPools` from `ObservabilitySnapshot`, hiding active proxied Chrome processes.
     - `BatchCreateModal.svelte` & `RepeatTaskModal.svelte`: hardcode empty proxy config with no proxy/unique-proxy/pool UI.
     - `BatchFromFlow.svelte`: requires non-empty `proxyCountry` to enable proxy routing instead of allowing pool-wide unique proxies, lacks per-task proxy/isolation toggle, `tags`, `timeout`.
     - `ProxyPanel.svelte`: lacks bulk proxy import, "Check Health Now" trigger, active-lease visibility, and typed Wails bindings.
     - `TaskDetail.svelte`: hides Proxy section when `server` is empty (hiding `geo`, `fallback`, runtime-assigned proxy).
     - No Runtime/Parallel Execution config UI for `QueueConcurrency`, `ProxyConcurrency`, `BrowserPoolSize`, `BrowserMaxTabs` / Process-Per-Task & Unique-Proxy enforcement.

---

## PART 2 — SOLUTION RANKING (`/solution-ranker`)

### 1. TASK ANALYSIS

- **Intent:** Guarantee that running **10–20 parallel CDP tasks spawns 10–20 separate Chromium OS processes (1 process per task) with strictly 1 distinct active proxy per process** (never reusing an active proxy across concurrent processes, and never collapsing tasks into tabs), exposed consistently across Core Backend, MCP Server, and Svelte Frontend.
- **Constraints:**
  - Preserve backwards compatibility for existing public Go / Wails / MCP APIs and passing tests (`TestRunTaskProxiedSingleHeadedPoolReuse`, `TestProxyPoolMetricsAggregatesAllProxyPools`, `TestAppInitBrowserAndPoolHeadedWiring`).
  - Keep strict 3-group Go import style, small functions (`<50` lines), mutex discipline, SQLite migrations in `database/`, no `console.log` in TS/Svelte, immutable Svelte stores.
  - Never leak temporary `--user-data-dir` directories, orphaned Chrome processes, idle `proxyPools`, or proxy `Reservation` counts.
  - Mask all proxy credentials in API responses, logs, and task events.
- **Scope:**
  - Core Engine: `internal/models`, `internal/validation`, `internal/database`, `internal/proxy`, `internal/localproxy`, `internal/queue`, `internal/browser`, `internal/batch`, `internal/repeat`, `app*.go`
  - MCP Interface: `mcp_server.go`, `mcp_tools_more.go`
  - UI & Bindings: `frontend/wailsjs/`, `frontend/src/lib/`, `frontend/src/components/`, `frontend/src/App.svelte`
- **Dependencies:**
  - `chromedp` v0.14.2 (`ExecAllocator`, `UserDataDir`, `ProxyServer`)
  - SQLite (`internal/database/migrations.go`)
  - Local SOCKS5/HTTP auth-bridging gateway (`internal/localproxy`)
  - Wails bindings & Svelte 3 + TypeScript + Vitest
- **Edge Cases:**
  - Fewer unique healthy proxies than concurrent tasks (e.g., 12 proxies for 20 tasks): queue waits cleanly for a lease release (`ErrProxyInUse` / capacity-backed requeue) when `Fallback == ProxyFallbackStrict` or `UniqueProxyPerProcess == true`, rather than silently duplicating a proxy across two live processes.
  - Two proxies sharing the same `host:port` with different `username:password` (session proxies).
  - Task cancellation, crash, panic, or `enqueueTaskStateChange` failure releasing both Chrome process (`userDataDir` cleanup) and proxy `Reservation`.
  - Rapid startup before background health checks run (on-demand health check + optional unverified/healthy selection or instant check API).
- **Success Criteria:**
  1. 20 parallel tasks produce **20 distinct Chromium OS PIDs / ExecAllocator launches**.
  2. All concurrent active tasks use **20 distinct proxy IDs / servers** with zero active overlaps verified under `-race`.
  3. Zero leaked `r.proxyPools` goroutines, zero leaked temp profiles, zero leaked proxy reservations.
  4. Full end-to-end parity in App, Batch, Repeat, Recorder playback, MCP, and Svelte Frontend.

### 2. SOLUTION VARIANTS

#### Variant A — Minimal & Pragmatic (Config Tuning + Exclusive Lock Patch)
- **Approach Summary:** Change default `BrowserMaxTabs` from `20` to `1`, add an atomic exclusive lock flag in `proxy.Manager.ReserveProxyWithFallback`, and patch `BatchCreateModal` + `mcp_tools_more.go` to pass `Geo` / `Fallback`.
- **Files Affected:** `app.go`, `internal/proxy/manager.go`, `internal/browser/proxy_pool.go`, `mcp_tools_more.go`, `frontend/src/components/BatchCreateModal.svelte`.
- **Key Code Changes:**
  - Lower `BrowserMaxTabs: 1` in `DefaultAppConfig()`.
  - Hold `m.mu.Lock()` continuously across selection and `activeReservations++`.
  - Add `ProxyPool` key suffix for credentials.
- **Trade-offs:** Minimal code diff, low immediate test disruption, **but** still leaves `r.proxyPools` leaking a `BrowserPool` per ephemeral `localproxy` port forever, lacks isolated `--user-data-dir` per Chrome process, lacks `proxy_fallback`/unique-proxy DB persistence, and leaves Repeat/Playback/Frontend/MCP gaps unaddressed.
- **Risk Level:** Medium (hidden resource leaks under 20+ sustained proxy rotations).
- **Estimated Complexity:** Low.

#### Variant B — Robust & Scalable (Per-Task Process Isolation + Strict Unique Lease Pool + API Parity)
- **Approach Summary:** Introduce `ProxyFallback` + `UniqueProxyPerTask` + `IsolatedBrowser` semantics cleanly into `models`, SQLite migrations, `proxy.Manager` (atomic exclusive lease + release), `browser.Runner` (isolated per-process `--user-data-dir` + ephemeral one-shot/idle-reaped proxy pools + active PID telemetry), `queue` (auto-proxy for any pool proxy + resolved-proxy persistence), plus full App/Batch/Repeat/MCP/Frontend controls.
- **Files Affected:** `internal/models/*`, `internal/database/*`, `internal/validation/*`, `internal/proxy/*`, `internal/localproxy/*`, `internal/queue/*`, `internal/browser/*`, `internal/batch/*`, `internal/repeat/*`, `app*.go`, `mcp*.go`, `frontend/src/*`, `frontend/wailsjs/*`.
- **Key Code Changes:**
  - Atomic `ReserveProxyWithOptions(..., exclusive bool)` in `proxy.Manager` checking `activeReservations[p.ID] == 0` under a single mutex hold.
  - `Runner` `BrowserPool` + `isolatedProcess` execution path: unique temp `chromedp.UserDataDir(dir)` removed in `defer cleanup()`, credential-aware `proxyPoolKey`, automatic eviction/direct isolated launch when `MaxTabs == 1`, active process PID tracking in `ObservabilitySnapshot` & `/metrics`.
  - Queue `autoProxy` activated for `Geo != "" || Fallback != "" || UniquePerTask || RequireProxy`, leak-free cleanup, and safe task runtime-proxy persistence.
  - Full MCP toolset (`run_batch`, `wait_for_batch`, `create_repeated_task`, `bulk_add_proxies`, `check_proxies_health`, routing presets, runtime config) + Frontend UI parity.
- **Trade-offs:** Broader changeset across backend, MCP, and Svelte UI, requiring careful synchronization of types and thorough regression tests, **but** cleanly fits existing interfaces, guarantees zero leaks under high load, preserves backwards compatibility, and ships complete observability + user controls.
- **Risk Level:** Low (incremental, well-tested seams across existing packages).
- **Estimated Complexity:** Medium-High.

#### Variant C — Optimal Architecture (Full Micro-Orchestrator Rewrite with Dedicated Proxy Scheduler Daemon)
- **Approach Summary:** Replace `queue.Queue` + `browser.BrowserPool` with a new process-supervisor daemon spawning long-lived external Chrome worker processes over IPC with dynamic CDP target proxy bindings (`Fetch.enable` / per-context incognito `Target.createBrowserContext` with `proxyServer`).
- **Files Affected:** Full rewrite of `internal/queue/`, `internal/browser/`, `internal/proxy/`, `app*.go`.
- **Key Code Changes:** New worker-supervisor state machine, custom IPC protocol, dynamic CDP `BrowserContext` proxy injection.
- **Trade-offs:** Chromium's `Target.createBrowserContext` proxy override shares a single OS process (violating the explicit requirement that **20 tasks spawn 20 separate Chromium OS processes**!) unless combined with separate `ExecAllocator` processes anyway, while risking breaking existing queue/pool contracts and test suites.
- **Risk Level:** High (architectural rewrite + violates 20-OS-process requirement if relying on incognito contexts).
- **Estimated Complexity:** High.

### 3. COMPARISON MATRIX (`/80`)

| Dimension | Variant A (Minimal) | Variant B (Robust & Scalable) | Variant C (Full Rewrite) |
|---|---|---|---|
| **Correctness** (exact behavior, no bugs/regressions) | 5 | 10 | 6 |
| **Maintainability** (clean, readable, well-factored) | 6 | 9 | 7 |
| **Performance** (scalable concurrency, no leaks) | 4 | 9 | 8 |
| **Testability** (unit + integration + `-race`) | 6 | 9 | 6 |
| **Risk** (10 = safest, lowest chance of breaking code) | 5 | 9 | 4 |
| **Simplicity** (appropriately concise, no over-engineering) | 9 | 8 | 4 |
| **Extensibility** (clean growth paths for MCP/UI/API) | 5 | 9 | 8 |
| **Convention Fit** (`AGENTS.md`, Wails, Svelte, Go style) | 6 | 10 | 5 |
| **Total Score** | **46 / 80** | **73 / 80** | **48 / 80** |

### 4. RECOMMENDATION

- **Winner:** **Variant B — Robust & Scalable (73/80)**.
- **Rationale:**
  - Directly satisfies **20 separate Chromium OS processes × 20 separate active proxies** without fighting FlowPilot's `chromedp.ExecAllocator` + `localproxy` + `queue.Queue` + `proxy.Manager` architecture.
  - Fixes every real production hazard (proxy reservation race, proxy share collisions, credential-less pool key collisions, `proxyPools` goroutine/memory leak, `ClearCookies` cross-tab corruption, missing `--user-data-dir` isolation, SQLite missing `proxy_fallback`, reservation leak on state-change error, MCP/Frontend gaps) while staying 100% backwards-compatible with existing tests and APIs.
  - Why not A: leaves goroutine/pool leaks, missing profile isolation, and broken MCP/Frontend wiring.
  - Why not C: over-engineered, risky rewrite, and CDP browser contexts share one OS process rather than launching 20 isolated Chromium processes.

### 5. IMPLEMENTATION PLAN

1. **Models, Validation & Database:** Extend `ProxyConfig`, `Task`, `AdvancedBatchInput`, `BatchTaskInput`, `RepeatTaskInput`, `AppConfig` cleanly; add SQLite migrations for `tasks` & `schedules` (`proxy_fallback`, `proxy_unique`, `isolated_browser`, `assigned_proxy_server`, etc.); validate batch proxy inputs.
2. **Proxy Manager & Local Gateway:** Fix mutex race in `ReserveProxyWithFallback`, add exclusive-lease mode (`activeReservations[id] == 0`), support pool-wide unique auto-assignment without mandatory geo, add on-demand health check (`CheckAllProxies`), add dial timeout to `localproxy` TLS CONNECT, add `BulkAddProxies`.
3. **Browser Process Isolation & Telemetry:** Include credential hash in `proxyPoolKey`, assign isolated temporary `--user-data-dir` per Chrome process (auto-removed on exit), support isolated 1-process-per-task (`BrowserMaxTabs=1` / `ProcessPerTask`) without leaking persistent entries in `r.proxyPools`, track live Chrome process PIDs/count across `ObservabilitySnapshot`, `GetSystemHealth`, and Prometheus `/metrics`.
4. **Queue, Batch & Repeat:** Fix reservation leak, activate unique auto-proxy across queue/batch/repeat, persist safe assigned proxy metadata onto running/completed tasks, and make `CreateBatch` transactional.
5. **App, MCP & Frontend Parity:** Expose `RunBatch`, `WaitForBatch`, `BulkAddProxies`, `CheckProxiesHealth`, `GetRuntimeConfig`, `UpdateRuntimeConfig`, `PlayRecordedFlow` proxy params across `App`, `mcp_server.go`/`mcp_tools_more.go`, `frontend/wailsjs/`, and Svelte components (`ObservabilityPanel`, `BatchCreateModal`, `BatchFromFlow`, `RepeatTaskModal`, `ProxyPanel`, `TaskDetail`, Settings).

### 6. TESTING STRATEGY

- **Unit & Race Tests:**
  - `internal/proxy`: 20+ concurrent goroutines calling exclusive reservation against 20 proxies yield 20 distinct proxy IDs; 20 goroutines against 10 proxies strictly cap active leases at 10 without reuse; credential-differentiated selection; bulk add; on-demand health check.
  - `internal/browser`: 20 concurrent tasks launch 20 distinct browser processes with distinct `userDataDir` paths cleaned up after finish; credential-differentiated `proxyPoolKey`; zero leaked `r.proxyPools` goroutines after task completion.
  - `internal/queue` + `app_test.go`: 20-task parallel batch dequeues concurrently with 20 healthy proxies -> 20 distinct assigned proxies, 20 isolated browser executions, zero leaked reservations on cancellation or error.
- **Real Headed Chromium + Proxy Integration Tests (`google-chrome` / `DISPLAY`):**
  - Spin up 20 in-process HTTP/SOCKS5 test proxies and run 20 parallel headed CDP tasks hitting a local target server; assert **20 distinct OS Chromium PIDs** existed and **all 20 proxies each served at least 1 distinct task request** with zero cross-proxy leaks.
- **MCP & Frontend Checks:**
  - `mcp_e2e_test.go` covering `bulk_add_proxies`, `update_runtime_config`, `run_batch` / `wait_for_batch` with `uniqueProxyPerTask` + `isolatedProcess`, `create_repeated_task`, routing presets, `play_flow`.
  - `go vet -tags=dev ./...`, `go test -tags=dev -race ./...`, and `npm run check && npm run test` in `frontend/`.

---

## PART 3 — PROMPT OPTIMIZATION (`/pro-prompts-enhanced`)

### 1. PROMPT ANALYSIS

Evaluating the user's raw prompt against 8 prompt-engineering dimensions:

| Dimension | Score (/10) | Assessment |
|---|---|---|
| **Clarity** | 5 | Clear high-level desire ("20 tasks → 20 Chrome processes, each with its own new proxy"), but phrasing repeats clauses and mixes audit, prompt-writing, and implementation steps in one run-on sentence. |
| **Specificity** | 6 | Names exact targets (10–20 parallel CDP browsers, 20 Chrome processes, 1 distinct proxy per process, MCP + frontend + full project) and references specific skills, yet leaves edge-case policy (fewer proxies than tasks, process isolation guarantees, API fields) unstated. |
| **Structure** | 3 | Single unstructured paragraph combining exploration, bug-hunting, skill constraints, prompt generation, and full implementation. |
| **Context** | 5 | Assumes deep FlowPilot architecture awareness (`chromedp`, `BrowserPool`, `proxyPools`, `localproxy`, MCP server, Wails/Svelte frontend, SQLite) without enumerating which subsystems are in scope. |
| **Output Control** | 4 | Requests a prompt file first and full implementation second, but does not specify exact deliverable artifacts, file format, acceptance metrics, or verification commands. |
| **Edge Cases** | 3 | Does not specify behavior when `<20` unique healthy proxies exist, when two proxies share host:port with different credentials, when tasks cancel/fail mid-flight, or how credentials must remain masked. |
| **Chain-of-Thought** | 4 | Hints at "first read codebase -> understand -> write prompt -> implement", but lacks structured audit -> architecture -> implementation -> verification gates. |
| **Reusability** | 4 | Tightly coupled to one conversational ask rather than parameterized for repeatable audits, CI checks, or live MCP/Frontend batch runs. |
| **Original Total** | **34 / 80** | Weak structure, edge-case coverage, and output verification contracts limit reliable autonomous execution. |

---

### 2. OPTIMIZED VARIANTS

#### Variant A — Structured Enhancement (Organized Prompt for Daily Engineering & MCP/UI Runs)

```markdown
You are executing a production engineering upgrade on FlowPilot (`flowpilot`, Go + chromedp + Wails + MCP + Svelte).

## Goal
Guarantee that running 10–20 parallel browser automation tasks launches 10–20 isolated Chromium OS processes (1 Chrome process per task, never collapsed into shared tabs) and assigns strictly 1 distinct active proxy per Chromium process (never sharing an active proxy across concurrent processes), wired cleanly across Backend, MCP Server, and Svelte Frontend.

## Phase 1 — Codebase Audit & Unwired Inventory
Inspect and pinpoint exact files/lines where:
1. `BrowserPool` (`internal/browser/pool.go`, `proxy_pool.go`, `app.go`) reuses browsers via `MaxTabs > 1`, lacks per-process `UserDataDir`, wipes sibling tabs via `ClearCookies`, ignores proxy auth credentials in `proxyPoolKey`, or leaks entries in `r.proxyPools`.
2. `proxy.Manager` (`internal/proxy/manager.go`) and `queue.Queue` (`internal/queue/queue.go`) allow race conditions or proxy sharing under concurrent dequeue, omit pool-wide auto-proxy without `geo`, or leak reservations on errors.
3. Database (`internal/database/`), Validation (`internal/validation/`), Batch/Repeat/Recorder, MCP (`mcp_server.go`, `mcp_tools_more.go`), and Frontend (`frontend/src/`) drop proxy fields or hide runtime process/proxy controls.

## Phase 2 — Production Implementation Requirements
1. **Isolated Chromium Processes:** Enforce 1 process per task mode (`ProcessPerTask` / `MaxTabs=1`), isolated ephemeral `--user-data-dir` cleaned on exit, credential-aware `proxyPoolKey`, and leak-free `proxyPools` cleanup + active PID telemetry.
2. **Exclusive Proxy Leases:** Fix mutex race in `ReserveProxyWithFallback`, enforce `activeReservations[id] == 0` in unique-proxy mode (wait cleanly or fail explicitly if unique proxies are exhausted), trigger on-demand health checks, and persist masked assigned-proxy metadata to task records.
3. **Full Ecosystem Parity:** Wire batch/repeat/playback/runtime options, SQLite migrations (`proxy_fallback`, isolation/unique flags), MCP tools (`run_batch`, `wait_for_batch`, `bulk_add_proxies`, `check_proxies_health`, `update_runtime_config`, `create_repeated_task`, routing presets), Wails bindings, and Svelte UI (batch/repeat/proxy/observability/settings panels).

## Phase 3 — Verification
Provide concrete test proofs with `-race`: 20 concurrent tasks -> 20 distinct Chrome processes × 20 distinct proxies, plus `go vet -tags=dev ./...`, `go test -tags=dev -race ./...`, and `npm run check && npm run test`.
```

---

#### Variant B — Chain-of-Thought / Reasoning (Deep-Audit & Root-Cause Architecture Mode)

```markdown
Before writing or editing any code in FlowPilot, reason step-by-step from root cause to production proof about parallel CDP process and proxy isolation.

### Step 1: Trace the Live Lifecycle of 20 Parallel Tasks
Walk chronologically through what currently happens when 20 tasks start concurrently:
1. Entrypoints (`App.CreateBatch`, `CreateBatchFromFlow`, `CreateRepeatedTask`, MCP `create_batch`, Frontend modals) -> DB insert (`tasks`, `schedules`) -> `Queue.Submit`.
2. `Queue.dequeueRunnableLocked` -> `proxyUsageForItemLocked` -> `prepareAutoProxy` -> `proxy.Manager.ReserveProxyWithFallback` -> `localproxy.Manager.Endpoint`.
3. `browser.Runner.RunTask` -> `acquireBrowserContext` -> `getPoolForProxy` -> `BrowserPool.Acquire` -> `createBrowser` -> `ClearCookies` -> task steps -> cleanup.
At every hop, identify explicitly: (a) where processes collapse into tabs, (b) where active proxies can collide or leak, (c) where state/credentials/telemetry fail to propagate.

### Step 2: Design Invariants Before Patching
Define hard runtime invariants:
- **Process Invariant:** `active_concurrent_tasks(N) => live_chromium_processes(N)`, each with an isolated temporary `--user-data-dir` removed on task completion and zero leaked `BrowserPool` goroutines.
- **Proxy Invariant:** In unique-proxy mode, for all concurrently executing tasks `t_i != t_j`, `assigned_proxy_id(t_i) != assigned_proxy_id(t_j)`. If `available_unique_proxies < running_demand`, tasks wait cleanly in queue rather than reusing an active proxy.
- **Security & Observability Invariant:** Proxy credentials remain AES-encrypted at rest and masked in UI/MCP/logs/metrics, while live active Chrome process counts, PIDs, proxy leases, and `proxyPools` stats surface in UI, Prometheus `/metrics`, and MCP.

### Step 3: Execute Ranked Changes & Prove Them
1. Rank edge cases (session proxies sharing `host:port`, cancellation mid-launch, failed `enqueueTaskStateChange`, unverified proxies, offline health check targets).
2. Implement changes module-by-module following Go 3-group imports, `<50`-line functions, and immutable Svelte stores.
3. Run unit, race, real-Chrome multi-proxy integration, MCP E2E, and frontend type/unit suites to prove invariants hold empirically.
```

---

#### Variant C — Maximum Precision (Production Prompt + Direct Execution Spec for MCP & Frontend)

```markdown
# FlowPilot Production Spec: 20 Parallel Isolated CDP Chromium Processes × 20 Unique Proxies

## Role & Constraints
Act as Lead Systems & Full-Stack Engineer on `flowpilot` (Go 1.26, `chromedp` v0.14.2, SQLite/libsql, Wails v2, MCP SDK v1.8.0, Svelte 3 + TypeScript). Follow `AGENTS.md`: 3-group Go imports, `fmt.Errorf("...: %w", err)`, functions `<50` lines, SQLite migrations only in `internal/database/`, never expose unmasked proxy credentials, immutable Svelte stores, zero `console.log`.

## Exact Architectural Deliverables

### 1. Proxy & Queue Atomicity (`internal/proxy/`, `internal/localproxy/`, `internal/queue/`)
- Eliminate the mutex release window between `selectWithReservations` and `activeReservations[id]++`.
- Support exclusive proxy reservation (`UniqueProxyPerProcess` / `RequireUniqueProxy`): strictly select only proxies with `activeReservations[p.ID] == 0`; when none are unreserved, return a clear retryable wait condition (`HasAvailableProxy` respects exclusivity) instead of reusing an active proxy.
- Enable `autoProxy` when explicit geo/fallback OR unique-pool mode is requested (no mandatory country requirement when pulling any healthy unique proxy from pool).
- Guarantee reservation release on `enqueueTaskStateChange` failure, context cancellation, and panics; annotate task runtime state/metadata with safe masked proxy info (`server`, `protocol`, `geo`).
- Add on-demand `CheckAllProxies(ctx)` and TLS dial timeout in `internal/localproxy/socks5.go`.

### 2. Isolated Chromium Process Execution (`internal/browser/`, `app.go`)
- Key `r.proxyPools` using protocol + server + SHA-256 credential fingerprint so rotating/session accounts never collide.
- Implement per-process `--user-data-dir` creation and guaranteed removal on teardown; run dedicated isolated browser processes (`ProcessPerTask` / `MaxTabs = 1`) without mutating shared pools or leaking one-shot `BrowserPool` goroutines in `r.proxyPools`.
- Expose active isolated Chrome process counts and pool telemetry across `PoolStats`, `ProxyPoolMetrics`, `ObservabilitySnapshot`, `GetSystemHealth`, and Prometheus `/metrics`.

### 3. Schema, Validation & Transactions (`internal/models/`, `internal/database/`, `internal/validation/`, `internal/batch/`, `internal/repeat/`, `app*.go`)
- Persist `proxy_fallback`, `proxy_unique`, `isolated_browser`, and safe `assigned_proxy` metadata in `tasks` and `schedules` migrations.
- Make `App.CreateBatch` transactional (`CreateTaskTx` + `CreateBatchGroupTx`); validate batch & fallback proxy settings in `internal/validation`.
- Add `App.BulkAddProxies`, `App.CheckProxiesHealth`, `App.GetRuntimeConfig`, `App.UpdateRuntimeConfig`, and proxy support to `PlayRecordedFlow` / `CreateTaskFromFlow`.

### 4. MCP & Frontend Full-Stack Parity (`mcp_server.go`, `mcp_tools_more.go`, `frontend/src/`, `frontend/wailsjs/`)
- **MCP:** Update `create_task`, `create_batch`, `create_batch_from_flow`, `create_task_from_flow`, `play_flow` with proxy routing + `uniqueProxyPerTask` + `isolatedProcess`. Add `run_batch`, `wait_for_batch`, `create_repeated_task`, `bulk_add_proxies`, `check_proxies_health`, `list_proxy_country_stats`, `list_proxy_routing_presets`, `create_proxy_routing_preset`, `delete_proxy_routing_preset`, `get_local_proxy_gateway_stats`, `get_runtime_config`, `update_runtime_config`.
- **Frontend:** Wire `proxyPools` + isolated process counters into `ObservabilityPanel.svelte` and `lib/observability.ts`; add bulk import + Check Health + active leases to `ProxyPanel.svelte`; add unique-proxy/process controls to `BatchCreateModal.svelte`, `BatchFromFlow.svelte`, `RepeatTaskModal.svelte`, `TaskDetail.svelte`, and Runtime Parallel Settings UI.

## Verification Gate (Required)
Execute and verify **all** pass after final edit:
1. `go vet -tags=dev ./...`
2. `go test -tags=dev -race ./...` (including deterministic 20-process × 20-unique-proxy tests + real `google-chrome` / `xvfb-run` multi-proxy test + MCP E2E test)
3. `cd frontend && npm run check && npm run test`

## Operational Prompt (Copy-Paste Ready to Trigger a 20-Process Unique-Proxy Run via MCP)
> "First call `check_proxies_health` and confirm at least 20 healthy proxies exist (if not, call `bulk_add_proxies` with the 20 proxies and re-check health). Call `update_runtime_config` with `queueConcurrency: 20`, `proxyConcurrency: 20`, `browserPoolSize: 20`, `browserMaxTabs: 1`, `processPerTask: true`, `uniqueProxyPerProcess: true`. Then call `run_batch` with 20 target URLs/steps, `autoStart: true`, `uniqueProxyPerTask: true`, `isolatedProcess: true`, `proxyFallback: "strict"`, and wait until all 20 complete. Return each task ID, status, assigned proxy server/country, and active Chrome process count confirming 20 isolated Chromium processes ran with 20 unique proxies."
```

---

### 3. COMPARISON MATRIX (`/80`)

| Dimension | Original Prompt | Variant A (Structured) | Variant B (Chain-of-Thought) | Variant C (Max Precision) |
|---|---|---|---|---|
| **Clarity** | 5 | 9 | 8 | 10 |
| **Specificity** | 6 | 8 | 8 | 10 |
| **Structure** | 3 | 9 | 9 | 10 |
| **Context** | 5 | 8 | 9 | 10 |
| **Output Control** | 4 | 8 | 8 | 10 |
| **Edge Cases** | 3 | 7 | 9 | 9 |
| **Chain-of-Thought** | 4 | 6 | 10 | 8 |
| **Reusability** | 4 | 9 | 8 | 9 |
| **Total Score** | **34 / 80** | **64 / 80** | **69 / 80** | **76 / 80** |

---

### 4. RECOMMENDATION

- **Winner:** **Variant C — Maximum Precision (76/80)** for full-project implementation and live MCP 20-browser batch execution.
- **Why it wins:** Maps directly onto FlowPilot's exact Go packages, MCP schemas, SQLite migrations, Wails bindings, and Svelte UI while bundling an actionable copy-paste MCP operational prompt to trigger 20 isolated Chromium processes × 20 unique proxies immediately.
- **When to use alternatives:**
  - Use **Variant A (Structured)** for quick feature PRs or everyday batch workflow runs where brevity matters.
  - Use **Variant B (Chain-of-Thought)** when debugging subtle concurrency races, proxy leaks, or Chrome crash diagnostics before making edits.

---

### 5. APPLIED TECHNIQUES

| Technique | Why It Helps Here |
|---|---|
| **Explicit File & Symbol Grounding** | Prevents guessing API shapes across Go, Wails, MCP, and Svelte components. |
| **Hard System Invariants** | Translates "20 processes × 20 unique proxies" into testable race-free mathematical guarantees (`activeReservations == 0`, 1 PID per task). |
| **Phase Gating & Fail-Safe Fallbacks** | Forces handling `<20` unique proxies, shared `host:port` credentials, and error/cancel cleanup paths upfront. |
| **Operational Ready-to-Run MCP Prompt** | Bridges engineering specification directly to daily MCP + Frontend execution without ambiguity. |
