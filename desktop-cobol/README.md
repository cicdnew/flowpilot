# FlowPilot Desktop — COBOL Zero-GC Native Engine (`desktop-cobol`)

High-performance native GnuCOBOL (`cobc 3.2.0` -> C/native machine code) + C platform driver (`libsqlite3` + OpenSSL `libcrypto` + POSIX pthreads/poll + GTK3) implementation of FlowPilot.

## Architecture & Performance Optimizations

1. **Zero-GC Static Fixed-Record Core (`src/FLOWPILOT-TYPES.cpy`, `QUEUE-ENGINE.cob`, `PROXY-ENGINE.cob`)**:
   - Task queue (`WS-TASK-TABLE`, `OCCURS 2048`) and proxy lease table (`WS-PROXY-TABLE`, `OCCURS 512`) live in static contiguous `WORKING-STORAGE` binary (`COMP-5`) + fixed ASCII slots with zero heap allocations or garbage collection pauses during priority dequeue and unique-proxy reservation.
2. **COBOL-Driven Orchestration (`src/FLOWPILOT-MAIN.cob`, `BENCH-ENGINE.cob`)**:
   - `FPQUEUEENQUEUE`, `FPQUEUEDEQUEUE`, `FPQUEUECOMPLETE`, `FPPROXYRESERVE`, and `FPPROXYRELEASE` execute priority selection, geo/fallback proxy matching, and telemetry accounting directly in compiled COBOL.
3. **Native C System Drivers (`c_shim/`)**:
   - `sqlite_crypto_shim.c`: Direct `libsqlite3` WAL + mmap prepared-statement persistence + OpenSSL `EVP_aes_256_gcm` `.encryption_key` parity.
   - `local_proxy.c`: Multi-threaded `pthread` + `poll` zero-auth loopback forwarder injecting HTTP Basic / SOCKS5 auth upstream without Chrome CDP `Fetch.enable` interception.
   - `chrome_cdp.c`: Direct `fork`/`execvp` Chrome spawner + non-blocking stderr WebSocket discovery + RFC 6455 WebSocket CDP client + lean Chrome flags.
   - `gtk_ui.c`: Native GTK3 desktop window (~43 MB idle GUI RSS / ~18–26 MB batch orchestrator RSS, zero WebKitGTK, ~179 KB binary).

## Build & Test

```bash
cd desktop-cobol
make
make test
./bin/flowpilot-cobol
```

### CLI & Benchmark Subcommands

- `./bin/flowpilot-cobol` — Launch GTK3 native desktop window
- `./bin/flowpilot-cobol --data-dir /tmp/fp gui-probe --hold-ms 2500` — Verify X11 window mapping & idle RSS JSON
- `./bin/flowpilot-cobol --data-dir /tmp/fp microbench --tasks 1000 --json` — DB batch + COBOL queue/proxy lease microbenchmark
- `./bin/flowpilot-cobol --data-dir /tmp/fp bench --tasks 20 --launch-slots 4 --url-base http://... --proxies-file proxies.json --json` — Parallel real Chrome + unique proxy benchmark
