# FlowPilot Native Runtime Benchmarks: Go+Wails vs Rust vs COBOL

Empirical performance, resource consumption, and end-to-end correctness comparison across:
1. **Go + Wails + WebKit2GTK (`build/bin/flowpilot`)** — baseline FlowPilot runtime
2. **Rust + Tokio + GTK3 (`desktop-rust/target/release/flowpilot-rust`)** — zero-WebKit async native runtime
3. **GnuCOBOL 3.2.0 + C/pthreads + GTK3 (`desktop-cobol/bin/flowpilot-cobol`)** — zero-GC static fixed-table core + native C drivers

All benchmarks executed sequentially on the same host (**2 CPU cores, 2,988 MB RAM, X11 `DISPLAY=:39.0`, real `/opt/google/chrome/google-chrome`**) using [`bench_harness.py`](bench_harness.py).

## 1. Binary Size, Build, Tests & Idle Desktop GUI Footprint

| Metric | Go + Wails (`flowpilot`) | Rust + GTK3 (`flowpilot-rust`) | COBOL + GTK3 (`flowpilot-cobol`) |
|---|---:|---:|---:|
| Release binary size | `136,130,640 B` (`130M`) | `2,114,856 B` (`2.1M`, **64.4× smaller**) | `182,960 B` (`179K`, **744× smaller**) |
| Clean/incremental build time | `1m22.965s` | `1m37s` (`cargo build --release`) | `23s` (`make clean && make && make test`) |
| Native unit test check | skipped on commit per request | `2/2` passed (`0.00s`) | `COBOL_UNIT_TEST_PASSED` (`500` tasks) |
| X11 window mapped (`DISPLAY=:39.0`) | Yes (`0x1e00001`) | Yes (`0x1e00007`) | Yes (`0x1e00007`) |
| Desktop GUI settled idle RSS | `462,432 KB` (`214,280` app + `248,152` WebKit2GTK) | `41,540 KB` (**11.1× lower**) | `43,996 KB` (**10.5× lower**) |
| 1,000-task DB batch insert | `283.13 ms` (`83,088 KB` RSS) | `11.15 ms` (**25.4× faster**, `20,928 KB` RSS) | `14.07 ms` (**20.1× faster**, `18,888 KB` RSS) |
| In-memory queue/proxy lease rate | Per-task DB/AES lookup | `899,928 leases/s` (`1.11 ms` / 1k) | `147,412 leases/s` (`6.78 ms` / 1k) |

## 2. 10 Real Chrome Processes — Direct (No Proxy, `--tasks 10 --launch-slots 4 --no-proxy`)

Each task opens a real headed Chrome instance on `DISPLAY=:39.0`, waits for `#out`, extracts `#out` via CDP, and verifies exact match against the local HTTP server.

| Metric | Go + Wails | Rust (`desktop-rust`) | COBOL (`desktop-cobol`) |
|---|---:|---:|---:|
| Completed / Total | `10 / 10` (`0` failed) | `10 / 10` (`0` failed) | `10 / 10` (`0` failed) |
| Distinct Chrome PIDs | `10` | `10` | `10` |
| Verified DOM extractions | `10` | `10` | `10` |
| Total wall-clock time | `71,259.32 ms` | `40,978.28 ms` (**1.74× faster**) | `33,979.61 ms` (**2.10× faster**) |
| Throughput | `0.140 tasks/s` | `0.244 tasks/s` | `0.294 tasks/s` |
| Peak orchestrator app RSS | `72,160 KB` | `17,752 KB` (**4.06× lower**) | `20,908 KB` (**3.45× lower**) |
| Peak Chrome process tree RSS | `7,603,312 KB` | `4,251,884 KB` (**44.1% lower**) | `4,249,040 KB` (**44.1% lower**) |
| Peak combined RSS (all processes) | `7,974,436 KB` | `4,429,368 KB` (**44.5% lower**) | `4,440,064 KB` (**44.3% lower**) |
| App process CPU (`user` / `sys`) | `15,730.0 ms` / `5,480.0 ms` | `1,159.7 ms` / `4,324.0 ms` (**13.6× lower user CPU**) | `690.9 ms` / `3,615.2 ms` (**22.8× lower user CPU**) |

## 3. 10 Real Chrome Processes × 10 Unique Authenticated HTTP Proxies (`--tasks 10 --launch-slots 4 --auth`)

Each Chrome task leases an exclusive upstream authenticated proxy and asserts traffic reaches its assigned upstream proxy listener before DOM extraction.

| Metric | Go + Wails | Rust (`desktop-rust`) | COBOL (`desktop-cobol`) |
|---|---:|---:|---:|
| Completed / Total | `0 / 10` (timed out at `318,851.53 ms`) | **`10 / 10`** (`0` failed) | **`10 / 10`** (`0` failed) |
| Distinct PIDs / Proxies / Upstream hits | N/A (timed out) | `10` / `10` / `10` | `10` / `10` / `10` |
| Verified DOM extractions | `0` | `10` | `10` |
| Total wall-clock time | `318,851.53 ms` (timeout) | **`37,904.58 ms`** (`0.264 tasks/s`) | **`44,863.25 ms`** (`0.223 tasks/s`) |
| Avg Chrome launch time | N/A | `1,167.1 ms` | `2,896.6 ms` |
| Peak orchestrator app RSS | `75,116 KB` | `20,776 KB` (**3.62× lower**) | `23,268 KB` (**3.23× lower**) |
| Peak Chrome tree RSS | `10,888,700 KB` | `4,213,268 KB` (**61.3% lower**) | `4,205,268 KB` (**61.4% lower**) |
| Peak combined RSS | `11,266,972 KB` | `4,394,876 KB` | `4,397,400 KB` |
| App process CPU (`user` / `sys`) | `46,160.0 ms` / `18,890.0 ms` | `1,183.3 ms` / `3,815.2 ms` | `1,209.6 ms` / `5,352.6 ms` |

## 4. 20 Real Chrome Processes × 20 Unique Authenticated Proxies (`--tasks 20 --launch-slots 4 --auth`)

- **Go baseline (`go test -tags=dev -v -timeout 240s -run TestRunTask20RealChromeProcessesWith20UniqueProxies ./internal/browser`)**: **`FAIL`** after `228.87s` (`5m35.39s` total including compilation) — 19 tasks took `37.69s`–`157.65s`, and task 16 failed (`context deadline exceeded` dialing CDP WebSocket).
- **Rust (`desktop-rust`)**: **`20 / 20` completed (`0` failed)**, `20` distinct PIDs, `20` distinct proxies, `20` upstream proxy hits, `20` verified extractions in **`64,831.30 ms`** (`0.308 tasks/s`, avg launch `1,038.3 ms`, peak app RSS `20,852 KB`, peak Chrome tree RSS `4,253,056 KB`, peak total RSS `4,440,504 KB`, `1,942.01 ms` user / `7,333.07 ms` sys CPU).
- **COBOL (`desktop-cobol`)**: **`20 / 20` completed (`0` failed)**, `20` distinct PIDs, `20` distinct proxies, `20` upstream proxy hits, `20` verified extractions in **`71,750.70 ms`** (`0.279 tasks/s`, avg launch `2,404.3 ms`, peak app RSS `25,876 KB`, peak Chrome tree RSS `4,167,744 KB`, peak total RSS `4,361,592 KB`, `1,698.57 ms` user / `8,689.91 ms` sys CPU).

## 5. Key Optimizations Driving These Gains

1. **Zero-WebKit2GTK GTK3 Desktop Shell**: Eliminates `WebKitNetworkProcess`, `WebKitWebProcess`, and Go runtime heap overhead (`~452 MiB` idle -> `~41–43 MiB` idle).
2. **Zero-Auth Loopback Proxy Tunneling**: Both Rust (`tokio`) and COBOL (`C pthread + poll`) run local loopback proxy tunnels injecting upstream credentials (`HTTP Basic` / `SOCKS5`) natively outside Chromium, completely eliminating Go/chromedp's per-request CDP `Fetch.enable` pause/continue overhead.
3. **Direct Stderr DevTools Discovery + Bounded Launch Semaphores**: Parses `DevTools listening on ws://...` directly off Chrome stderr without HTTP `/json/version` polling or Go's `50ms * workerID` stagger, and tunes per-instance Chromium flags (`--no-sandbox`, `--in-process-gpu`, `--renderer-process-limit=1`, `--js-flags=--max-old-space-size=256`).
4. **In-Memory Exclusive Proxy Leases + SQLite WAL Batching**: AES-256-GCM credentials are decrypted once on startup into O(1)/fixed-slot in-memory tables (Rust `Arc<Mutex>` slots / COBOL static `WORKING-STORAGE` tables), avoiding per-dequeue SQLite reads and AES decrypts.
5. **Independent Standalone Branches**:
   - `feat/desktop-rust` — self-contained `desktop-rust/` branched cleanly from `feat/headed-only-20261129`
   - `feat/desktop-cobol` — self-contained `desktop-cobol/` branched cleanly from `feat/headed-only-20261129`
   - `feat/rust-cobol-perf-desktop` — combined comparison branch (`desktop-rust/`, `desktop-cobol/`, and `benchmarks/`)
