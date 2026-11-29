# FlowPilot Headed-Only Optimization — Changes & Verification Checklist

## Summary of Changes Implemented

Following the initial verification of `flowpilot-headed-ratio` and the design review, FlowPilot was refactored to **run all interactive/desktop/MCP/Copilot tasks 100% headed** and remove per-task/90-10/UI/MCP/Copilot headless toggles, while keeping only a **process-level `-headless` flag in `cmd/agent`** for Chrome-less server environments.

### 1. Browser Runner, Pools & Recorder (`internal/browser/`, `internal/recorder/`)
- **Removed 90/10 switching and mode-split pools**: Removed `execCount`, `headlessRunInterval`, `nextExecutionHeadless()`, `forceHeadless`/`SetForceHeadless()`, `sharedPools`, `SharedPoolMetrics()`, `poolModeSuffix()`, `headlessOption()`, and `PoolConfig.Headless` from `internal/browser/browser.go`, `internal/browser/proxy_pool.go`, and `internal/browser/pool.go`. Direct runs now reuse the single base pool directly and proxied runs reuse a single pool per `protocol://server`.
- **Fixed headed Chrome allocator flags & shared automation defaults**: Added `DefaultAllocatorOptions(headless bool)` and `HeadedAllocatorOptions()` in `internal/browser/interactions.go`. Because `chromedp.DefaultExecAllocatorOptions` enables `chromedp.Headless` (which sets `headless`, `hide-scrollbars`, and `mute-audio`), headed mode clears all three (`headless=false`, `hide-scrollbars=false`, `mute-audio=false`) and applies shared GPU/JS-heap/translation flags across pooled runs, unpooled `createAllocator`, and `internal/recorder/recorder.go`.
- **Retained process-level server headless switch**: Added `Runner.SetHeadless(bool)` and `Runner.IsHeadless()` in `internal/browser/browser.go`, wired exclusively from `cmd/agent/main.go` (`-headless`, default `true`) via `agent.Config.Headless` in `internal/agent/agent.go`.
- **Updated browser/agent/queue tests**:
  - Replaced `internal/browser/headless_policy_test.go` with `internal/browser/headed_mode_test.go` using fake-chrome `ExecPath` scripts to verify exact Chrome argv flags (`--headless`, `--hide-scrollbars`, `--mute-audio` omitted in headed mode; `--headless` emitted in process-level agent mode; `--proxy-server` & single proxy pool reuse under `-race`).
  - Updated `internal/browser/browser_test.go`, `internal/browser/proxy_pool_test.go`, `internal/browser/chrome_integration_test.go`, `internal/browser/interaction_fixes_test.go`, `internal/browser/pool_lifetime_test.go`, `internal/browser/realweb_test.go`, `internal/browser/step_metrics_test.go`, `internal/queue/realweb_pipeline_test.go`, and `internal/agent/agent_test.go` (`TestAgentHeadlessConfigPropagatesToRunner`).

### 2. App, Models, Batch/Repeat/Schedules & SQLite
- **Decoupled standalone CLI mode from browser mode**: Renamed `App.headless` to `App.noGUI` in `app.go` (suppressing Wails runtime logs and duplicate embedded HTTP MCP in standalone `flowpilot mcp` mode without forcing headless Chrome) and initialized the shared pool in `App.initBrowserAndPool` with `browser.HeadedAllocatorOptions()`. Simplified `getSharedPoolMetrics()` in `app_metrics.go` and kept `"browser_pool"` health checks aligned in `app_monitoring.go`.
- **Removed per-task/batch/repeat/schedule `Headless` fields**:
  - Removed `Headless` fields (and `AdvancedBatchInput.BatchHeadless()`) from `internal/models/task.go`, `internal/models/batch.go`, `internal/models/repeat.go`, `internal/models/schedule.go`, `internal/models/models_test.go`.
  - Removed `Headless` parameters/fields from `app_tasks.go` (`CreateTaskParams`), `app_schedules.go` (`ScheduleParams`), `app_recorder.go` (`PlayRecordedFlow`), `internal/batch/batch.go`, `internal/batch/batch_test.go`, and `internal/repeat/repeat.go`.
- **Database schema & shared SQL column lists**:
  - Removed `headless INTEGER DEFAULT 1` from new `tasks` and `schedules` table definitions in `internal/database/sqlite.go`.
  - Extracted shared column constants `taskFullColumns`, `taskSummaryColumns`, and `scheduleColumns` in `internal/database/db_tasks.go`, `internal/database/db_batch.go`, and `internal/database/db_schedules.go`.
  - Added `TestLegacyHeadlessColumnsCompatibleOnReopen` in `internal/database/sqlite_test.go` (and updated `internal/database/db_schedule_resilience_test.go`) proving existing SQLite DBs containing legacy `headless` columns continue to open, insert, and query cleanly.

### 3. MCP, Copilot CLI/TUI, Wails Bindings & Frontend
- **MCP**: Removed `--force-headless` from `mcp_cli.go`, removed per-task/batch/play/schedule `headless` inputs & `boolOr` from `mcp_server.go` and `mcp_tools_more.go`, updated tool/instruction descriptions for visible headed execution, and updated `mcp_e2e_test.go` (`startCLIApp`, `noGUI`).
- **Copilot CLI/TUI**: Removed `--headless`, `SetHeadlessModeMsg`, `/headless`, `/no-headless`, `Config.Headless`, `SetHeadless()`, and `headless` parameters from `cmd/copilot/main.go`, `cmd/copilot/tui/model.go`, `cmd/copilot/tui/commands.go`, `cmd/copilot/tui/views.go`, `cmd/copilot/tui/commands_test.go`, `cmd/copilot/tui/model_test.go`, `internal/copilot/agent.go`, and `internal/copilot/tools.go`.
- **Wails Bindings & Frontend**:
  - Regenerated `frontend/wailsjs/` bindings (`App.d.ts`, `App.js`, `models.ts`) via `go build -buildvcs=false -tags bindings` + `tsoutputtype=classes` (so `PlayRecordedFlow` and models match Go signatures without hand-editing generated bindings).
  - Removed Headless checkboxes, state, and TypeScript `headless` properties from `frontend/src/components/FlowManager.svelte`, `frontend/src/components/SchedulePanel.svelte`, `frontend/src/components/RepeatTaskModal.svelte`, and `frontend/src/lib/types.ts`.
  - Updated `app_test.go`, `app_flow_regression_test.go`, and `app_metrics_test.go` (`TestAppInitBrowserAndPoolHeadedWiring`).
- **Preexisting test deadlock fix**: Fixed `select {}` runtime deadlock panic in `internal/plugin/process_test.go` (`time.Sleep(time.Hour)` in `hang` helper).

---

## Already Verified Here (Headless Container Without Chrome/Node)

- [x] `go vet -tags=dev ./...` (exit 0)
- [x] `go build -tags=dev ./...` (exit 0)
- [x] `go test -tags=dev -race -p 2 -count=1 ./...` — all 21 Go test packages passed (`-p 2` used because 4-way parallel package `-race` previously caused CPU/SQLite contention timeouts in `internal/queue`'s `TestExecuteTask/TaskTimeoutHandling` and `TestSubmit1000TasksP95Latency`; isolated `-race` `internal/queue` run also passed in `7.150s`)
- [x] Fake-chrome `ExecPath` argv verification (`TestRunTaskPooledAlwaysHeaded20Runs`, `TestRunTaskProxiedSingleHeadedPoolReuse`, `TestRunTaskConcurrent50RunsAlwaysHeaded`, `TestUnpooledAllocatorHeadedByDefaultAndHeadlessForAgent`), `TestAgentHeadlessConfigPropagatesToRunner`, `TestLegacyHeadlessColumnsCompatibleOnReopen`, and `TestAppInitBrowserAndPoolHeadedWiring`
- [x] `go test -tags=dev -bench=BenchmarkHeadedDirectPoolLookup -benchmem -run='^$' ./internal/browser` (`18.67 ns/op`, `0 B/op`, `0 allocs/op`)
- [x] Wails JS/TS bindings regenerated (`go build -buildvcs=false -tags bindings` + `tsoutputtype=classes`)

---

## Verification TODO on Other Machine (With Chrome, Display, Node.js & Desktop Build Tools)

### 1. Environment Prerequisites
- [ ] Confirm Git status and diff cleanly in the target checkout before pushing/merging (`git status`, `git diff`)
- [ ] Ensure Google Chrome / Chromium is installed and available on `$PATH` (`which google-chrome chromium chromium-browser`)
- [ ] Ensure a GUI display session (`DISPLAY` or `WAYLAND_DISPLAY`) is active for headed Chrome verification
- [ ] Ensure Node.js `22` / `npm` and Wails desktop libraries (`libgtk-3-dev` and `libwebkit2gtk-4.1-dev` on Linux per `.github/workflows/ci.yml`) are installed

### 2. Frontend Type-Check, Unit Tests & Production Bundle
- [ ] Install frontend dependencies:
  ```bash
  cd frontend && npm ci
  ```
- [ ] Run Svelte/TypeScript type check (verifies `FlowManager.svelte`, `SchedulePanel.svelte`, `RepeatTaskModal.svelte`, `types.ts`, and regenerated `wailsjs/` bindings):
  ```bash
  cd frontend && npm run check
  ```
- [ ] Run frontend Vitest unit tests:
  ```bash
  cd frontend && npm run test
  ```
- [ ] Run frontend production build + regenerate/confirm Wails bindings match `wails generate module`:
  ```bash
  cd frontend && npm run build
  cd .. && wails generate module && git diff --exit-code frontend/wailsjs/
  ```

### 3. Full Backend CI & Real Chrome / Display E2E Verification
- [ ] Run exact CI backend vet & full `-race` test suite with coverage:
  ```bash
  go vet -tags=dev ./...
  go test -tags=dev -race -coverprofile=cover.out ./...
  ```
- [ ] Build production desktop, MCP, Agent, and Copilot binaries:
  ```bash
  go build -o flowpilot .
  go build -o flowpilot-agent ./cmd/agent
  go build -o flowpilot-copilot ./cmd/copilot
  ```
- [ ] Run real-Chrome integration tests (previously skipped where Chrome was absent):
  ```bash
  go test -tags=dev -race -v ./internal/browser -run 'TestBrowserPoolAcquire|TestBrowserPoolStoppedReturnsError|TestBrowserPoolStopIdempotentChrome|TestBrowserPoolEvictIdle|TestBrowserPoolBrowserOutlivesFirstCallerContext|TestBrowserPoolReplacesKilledBrowser|TestPooledTaskCancellationInterruptsRunningStep|TestRunnerRunTask'
  ```
- [ ] Run full MCP End-to-End tests including headed `run_task`, HTTP transport, and compiled stdio `flowpilot mcp` binary (requires Chrome + active `DISPLAY`/`WAYLAND_DISPLAY`):
  ```bash
  go test -race -v -run 'TestMCP' .
  ```
- [ ] Run live headed real-web tests (without `REALWEB_HEADLESS=1`) and visually verify Chrome opens **visible windows with scrollbars & audio intact**:
  ```bash
  go test -tags=dev -v ./internal/queue -run TestRealWebPipeline
  ```

### 4. Manual Smoke Checks Across Entrypoints
- [ ] **Desktop Wails app** (`wails dev` or `./flowpilot`):
  - Confirm **Recorded Flows** header no longer shows a Headless checkbox and `Play` launches a visible headed Chrome window with scrollbars intact.
  - Confirm **Schedules** panel and **Repeat Task** modal have no Headless checkboxes and successfully create/run tasks in visible Chrome windows.
  - Open an existing pre-change `tasks.db` file (if available) to verify historical tasks/schedules load and execute cleanly.
- [ ] **MCP standalone & embedded (`./flowpilot mcp` / `FLOWPILOT_MCP_ADDR`)**:
  - Verify `flowpilot mcp --help` no longer lists `--force-headless`.
  - Verify `run_task` / `create_task` / `play_flow` tools spawn visible headed Chrome windows by default.
- [ ] **Copilot CLI (`./flowpilot-copilot`)**:
  - Verify `flowpilot-copilot --help` has no `--headless` flag, status bar shows `browser:visible`, and `/headless` / `/no-headless` commands are removed from command palette.
- [ ] **Headless Server Agent (`./flowpilot-agent`)**:
  - Verify `flowpilot-agent --help` lists `-headless` defaulting to `true` for Chrome-less server runs.
  - Verify `./flowpilot-agent -headless=true` launches headless Chrome (`--headless`), and `./flowpilot-agent -headless=false` opens visible headed Chrome windows on a machine with a display.
