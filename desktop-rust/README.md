# FlowPilot Desktop — Rust Native Engine (`desktop-rust`)

High-performance native Rust (`tokio` + `tokio-tungstenite` + `libsqlite3` + OpenSSL + GTK3) implementation of the FlowPilot runtime and desktop application.

## Why It Improves FlowPilot Runtime Performance

1. **Zero WebKitGTK / Node Shell Overhead**: Native GTK3 UI (`c_shim/gtk_ui.c`) eliminates `libwebkit2gtk-4.1`, WebKit subprocesses (`WebKitWebProcess`, `WebKitNetworkProcess`), and Go GC pauses — cutting idle desktop GUI RSS from ~452 MB (`462,432 KB`) to ~41 MB (`41,540 KB`) and keeping batch orchestrator RSS under ~21 MB.
2. **In-Memory Exclusive Proxy Leases (`src/proxy.rs`)**: Loads & AES-256-GCM decrypts proxy credentials once at startup, replacing per-dequeue SQLite queries + AES decryption with O(1)/in-memory slot leasing.
3. **Zero-Auth Loopback Proxy Tunnel (`start_zero_auth_tunnel`)**: Terminates local Chrome connections on `127.0.0.1:0` with no local auth handshake while injecting upstream HTTP Basic / SOCKS5 credentials asynchronously in `tokio`, eliminating per-request Chrome CDP `Fetch.enable` pauses.
4. **Instant Chrome DevTools Discovery & Tunable Launch Concurrency (`src/cdp.rs`, `src/queue.rs`)**: Reads `DevTools listening on ws://...` directly from Chrome stderr instead of polling, removes Go's `50ms * workerID` wake stagger and hardcoded `[2..4]` launch cap, and uses lean Chrome flags.
5. **Drop-In Data Parity**: Reads/writes FlowPilot's exact `<data-dir>/tasks.db` SQLite WAL schema and `.encryption_key` AES-256-GCM `[12B nonce | ciphertext | 16B tag]` format.

## Build & Test

```bash
cd desktop-rust
cargo test --offline
cargo build --release --offline
./target/release/flowpilot-rust
```

### CLI & Benchmark Subcommands

- `./target/release/flowpilot-rust` — Launch GTK3 native desktop window
- `./target/release/flowpilot-rust --data-dir /tmp/fp gui-probe --hold-ms 2000` — Verify X11 window mapping & idle RSS JSON
- `./target/release/flowpilot-rust --data-dir /tmp/fp microbench --tasks 1000 --proxies 100 --json` — DB batch + proxy lease microbenchmark
- `./target/release/flowpilot-rust --data-dir /tmp/fp bench --tasks 20 --launch-slots 6 --url-base http://... --proxies-file proxies.json --json` — Parallel real Chrome + unique proxy benchmark
