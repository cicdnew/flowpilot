#!/usr/bin/env python3
"""
Unified FlowPilot Benchmark & Empirical Proof Harness
Compares normal Go+Wails (`build/bin/flowpilot`), Rust native desktop (`flowpilot-rust`),
and COBOL native desktop (`flowpilot-cobol`) on:
  1. Binary footprint & cold desktop GUI X11 startup / idle RSS (including WebKit/child trees)
  2. Pure engine microbenchmark (1,000 task queue/batch/DB + unique proxy leases)
  3. Parallel Real Chrome Execution (N=10 and N=20 isolated Chrome OS processes x N unique proxies)
"""

import argparse
import base64
import json
import os
import resource
import select
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Dict, List, Optional, Tuple


class TargetStats:
    def __init__(self) -> None:
        self.lock = threading.Lock()
        self.paths: List[str] = []

    def record(self, path: str) -> None:
        with self.lock:
            self.paths.append(path)


def pick_non_loopback_ip() -> str:
    """Return a non-127.0.0.1 local IP if available so Chrome always routes requests through HTTP proxies."""
    for env_ip in [os.environ.get("FLOWPILOT_BENCH_HOST", "")]:
        if env_ip:
            return env_ip
    try:
        out = subprocess.check_output(["hostname", "-I"], text=True, timeout=2).strip()
        for tok in out.split():
            if not tok.startswith("127.") and ":" not in tok:
                return tok
    except Exception:
        pass
    return "127.0.0.1"


def start_target_http_server(port_out: List[int]) -> Tuple[ThreadingHTTPServer, TargetStats, str, threading.Thread]:
    stats = TargetStats()
    bind_host = pick_non_loopback_ip()

    class Handler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, format: str, *args: Any) -> None:
            return

        def do_GET(self) -> None:
            path = self.path.split("?", 1)[0]
            stats.record(path)
            body = (
                f"<!doctype html><html><head><title>Bench {path}</title></head>"
                f"<body><h1 id=\"out\">{path}</h1></body></html>"
            ).encode("utf-8")
            try:
                self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(body)))
                self.send_header("Connection", "close")
                self.end_headers()
                self.wfile.write(body)
            except (BrokenPipeError, ConnectionResetError):
                pass

    srv = ThreadingHTTPServer((bind_host, 0), Handler)
    srv.daemon_threads = True
    port_out.append(srv.server_address[1])
    t = threading.Thread(target=srv.serve_forever, daemon=True)
    t.start()
    return srv, stats, bind_host, t


class CountingHttpProxy:
    """Lightweight multithreaded HTTP + CONNECT proxy counting requests and verifying Basic auth if configured."""

    def __init__(self, expected_user: str = "", expected_pass: str = "") -> None:
        self.expected_user = expected_user
        self.expected_pass = expected_pass
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self.sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(128)
        self.port = self.sock.getsockname()[1]
        self.hits = 0
        self.lock = threading.Lock()
        self.stop_event = threading.Event()
        self.thread = threading.Thread(target=self._accept_loop, daemon=True)
        self.thread.start()

    def _auth_ok(self, headers_raw: bytes) -> bool:
        if not self.expected_user and not self.expected_pass:
            return True
        want = base64.b64encode(f"{self.expected_user}:{self.expected_pass}".encode()).decode()
        for line in headers_raw.split(b"\r\n"):
            if line.lower().startswith(b"proxy-authorization:"):
                val = line.split(b":", 1)[1].strip()
                if val.lower().startswith(b"basic "):
                    token = val[6:].strip().decode("ascii", errors="ignore")
                    return token == want
        return False

    def _accept_loop(self) -> None:
        self.sock.settimeout(0.2)
        while not self.stop_event.is_set():
            try:
                client, _ = self.sock.accept()
            except socket.timeout:
                continue
            except OSError:
                break
            t = threading.Thread(target=self._handle_client, args=(client,), daemon=True)
            t.start()

    def _relay(self, a: socket.socket, b: socket.socket) -> None:
        a.setblocking(False)
        b.setblocking(False)
        socks = [a, b]
        try:
            while not self.stop_event.is_set():
                r, _, _ = select.select(socks, [], [], 0.25)
                if not r:
                    continue
                for s in r:
                    other = b if s is a else a
                    data = s.recv(32768)
                    if not data:
                        return
                    other.sendall(data)
        except OSError:
            return

    def _handle_client(self, client: socket.socket) -> None:
        upstream: Optional[socket.socket] = None
        try:
            client.settimeout(5.0)
            buf = b""
            while b"\r\n\r\n" not in buf and len(buf) < 65536:
                chunk = client.recv(4096)
                if not chunk:
                    return
                buf += chunk
            hdr_end = buf.find(b"\r\n\r\n")
            if hdr_end < 0:
                return
            hdr = buf[:hdr_end]
            rest = buf[hdr_end + 4 :]
            lines = hdr.split(b"\r\n")
            if not lines:
                return
            parts = lines[0].decode("latin1").split()
            if len(parts) < 3:
                return
            method, target, version = parts[0].upper(), parts[1], parts[2]

            if not self._auth_ok(hdr):
                client.sendall(
                    b"HTTP/1.1 407 Proxy Authentication Required\r\n"
                    b"Proxy-Authenticate: Basic realm=\"FlowPilot\"\r\n"
                    b"Content-Length: 0\r\nConnection: close\r\n\r\n"
                )
                return

            if method == "CONNECT":
                host, _, pstr = target.partition(":")
                port = int(pstr or "443")
                upstream = socket.create_connection((host, port), timeout=5.0)
                with self.lock:
                    self.hits += 1
                client.sendall(b"HTTP/1.1 200 Connection Established\r\n\r\n")
                if rest:
                    upstream.sendall(rest)
                self._relay(client, upstream)
                return

            # Absolute HTTP proxy URL: http://host:port/path
            url = target
            if "://" in url:
                _, _, after = url.partition("://")
                hostport, _, path = after.partition("/")
                path = "/" + path
            else:
                hostport = ""
                path = url
            if ":" in hostport:
                host, _, pstr = hostport.partition(":")
                port = int(pstr)
            else:
                host, port = hostport, 80
            if not host:
                for ln in lines[1:]:
                    if ln.lower().startswith(b"host:"):
                        hp = ln.split(b":", 1)[1].strip().decode("latin1")
                        host, _, pstr = hp.partition(":")
                        port = int(pstr or "80")
                        break

            with self.lock:
                self.hits += 1
            upstream = socket.create_connection((host, port), timeout=5.0)
            req_lines = [f"{method} {path} {version}".encode("latin1")]
            for ln in lines[1:]:
                low = ln.lower()
                if low.startswith(b"proxy-authorization:") or low.startswith(b"proxy-connection:"):
                    continue
                req_lines.append(ln)
            out_req = b"\r\n".join(req_lines) + b"\r\n\r\n" + rest
            upstream.sendall(out_req)
            self._relay(client, upstream)
        except Exception:
            return
        finally:
            try:
                client.close()
            except OSError:
                pass
            if upstream is not None:
                try:
                    upstream.close()
                except OSError:
                    pass

    def close(self) -> None:
        self.stop_event.set()
        try:
            self.sock.close()
        except OSError:
            pass


def read_proc_tree_metrics(root_pid: int) -> Tuple[int, int, int, int]:
    """
    Returns (app_rss_kb, chrome_rss_kb, child_rss_kb, chrome_count) by walking /proc.
    """
    pids: Dict[int, Tuple[int, str, int]] = {}
    for entry in os.listdir("/proc"):
        if not entry.isdigit():
            continue
        pid = int(entry)
        try:
            with open(f"/proc/{pid}/stat", "r") as f:
                stat = f.read()
            rparen = stat.rfind(")")
            if rparen < 0:
                continue
            comm = stat[stat.find("(") + 1 : rparen]
            after = stat[rparen + 2 :].split()
            ppid = int(after[1])
            rss_kb = 0
            with open(f"/proc/{pid}/status", "r") as sf:
                for line in sf:
                    if line.startswith("VmRSS:"):
                        rss_kb = int(line.split()[1])
                        break
            pids[pid] = (ppid, comm, rss_kb)
        except OSError:
            continue

    children: Dict[int, List[int]] = {}
    for pid, (ppid, _, _) in pids.items():
        children.setdefault(ppid, []).append(pid)

    descendants = set()
    stack = [root_pid]
    while stack:
        cur = stack.pop()
        if cur in descendants:
            continue
        descendants.add(cur)
        for ch in children.get(cur, []):
            stack.append(ch)

    app_rss = pids.get(root_pid, (0, "", 0))[2]
    chrome_rss = 0
    other_child_rss = 0
    chrome_mains = 0
    for pid in descendants:
        if pid == root_pid:
            continue
        ppid, comm, rss = pids.get(pid, (0, "", 0))
        low = comm.lower()
        if "chrome" in low or "chromium" in low:
            chrome_rss += rss
            if ppid == root_pid:
                chrome_mains += 1
        else:
            other_child_rss += rss
    return app_rss, chrome_rss, other_child_rss, chrome_mains


class ProcSampler:
    def __init__(self, pid: int, interval: float = 0.05) -> None:
        self.pid = pid
        self.interval = interval
        self.stop_event = threading.Event()
        self.peak_app_rss_kb = 0
        self.peak_chrome_rss_kb = 0
        self.peak_child_rss_kb = 0
        self.peak_total_rss_kb = 0
        self.peak_chrome_mains = 0
        self.thread = threading.Thread(target=self._run, daemon=True)
        self.thread.start()

    def _run(self) -> None:
        while not self.stop_event.is_set():
            app_rss, ch_rss, oth_rss, ch_cnt = read_proc_tree_metrics(self.pid)
            tot = app_rss + ch_rss + oth_rss
            self.peak_app_rss_kb = max(self.peak_app_rss_kb, app_rss)
            self.peak_chrome_rss_kb = max(self.peak_chrome_rss_kb, ch_rss)
            self.peak_child_rss_kb = max(self.peak_child_rss_kb, oth_rss)
            self.peak_total_rss_kb = max(self.peak_total_rss_kb, tot)
            self.peak_chrome_mains = max(self.peak_chrome_mains, ch_cnt)
            time.sleep(self.interval)

    def stop(self) -> None:
        self.stop_event.set()
        self.thread.join(timeout=1.0)


def run_mcp_call(proc: subprocess.Popen, req_id: int, method: str, params: Dict[str, Any]) -> Dict[str, Any]:
    msg = json.dumps({"jsonrpc": "2.0", "id": req_id, "method": method, "params": params}) + "\n"
    assert proc.stdin is not None and proc.stdout is not None
    proc.stdin.write(msg.encode("utf-8"))
    proc.stdin.flush()
    while True:
        line = proc.stdout.readline()
        if not line:
            raise RuntimeError("EOF from flowpilot mcp")
        text = line.decode("utf-8", errors="replace").strip()
        if not text:
            continue
        obj = json.loads(text)
        if obj.get("id") == req_id:
            if "error" in obj:
                raise RuntimeError(f"MCP error for {method}: {obj['error']}")
            return obj["result"]


def call_mcp_tool(proc: subprocess.Popen, req_id: int, name: str, arguments: Dict[str, Any]) -> Any:
    res = run_mcp_call(proc, req_id, "tools/call", {"name": name, "arguments": arguments})
    if res.get("isError"):
        raise RuntimeError(f"Tool {name} failed: {res}")
    content = res.get("content", [])
    if content and content[0].get("type") == "text":
        txt = content[0]["text"]
        try:
            return json.loads(txt)
        except json.JSONDecodeError:
            return txt
    return res


def bench_go_parallel(
    go_bin: str,
    task_count: int,
    concurrency: int,
    with_auth: bool,
    headless: bool,
    data_dir: str,
    no_proxy: bool = False,
) -> Dict[str, Any]:
    if headless:
        raise RuntimeError("Normal Go flowpilot is headed-only under DISPLAY")

    srv_ports: List[int] = []
    srv, target_stats, target_host, _ = start_target_http_server(srv_ports)
    target_port = srv_ports[0]

    proxies: List[CountingHttpProxy] = []
    proxy_specs: List[Dict[str, Any]] = []
    if not no_proxy:
        for i in range(task_count):
            u = f"u{i}" if with_auth else ""
            pw = f"p{i}" if with_auth else ""
            p = CountingHttpProxy(u, pw)
            proxies.append(p)
            proxy_specs.append({
                "server": f"127.0.0.1:{p.port}",
                "protocol": "http",
                "username": u,
                "password": pw,
                "geo": "US",
            })

    with open(os.path.join(data_dir, "config.json"), "w") as cfgf:
        json.dump({"HealthCheckURL": f"http://{target_host}:{target_port}/health"}, cfgf)

    env = os.environ.copy()
    env["PATH"] = f"/opt/google/chrome:{env.get('PATH', '')}"
    proc = subprocess.Popen(
        [go_bin, "mcp", "--data-dir", data_dir, "--transport", "stdio"],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        env=env,
    )
    sampler = ProcSampler(proc.pid)
    rid = 1
    try:
        run_mcp_call(proc, rid, "initialize", {
            "protocolVersion": "2024-11-05",
            "capabilities": {},
            "clientInfo": {"name": "bench", "version": "1.0"},
        })
        rid += 1
        if not no_proxy:
            call_mcp_tool(proc, rid, "bulk_add_proxies", {"proxies": proxy_specs}); rid += 1
            hc_res = call_mcp_tool(proc, rid, "check_proxies_health", {}); rid += 1
            healthy_cnt = int((hc_res.get("result") or {}).get("healthy") or 0)
            if healthy_cnt != task_count:
                raise RuntimeError(f"Expected {task_count} healthy proxies, got {hc_res}")
            for p in proxies:
                with p.lock:
                    p.hits = 0
        call_mcp_tool(proc, rid, "update_runtime_config", {
            "queueConcurrency": max(concurrency, 1),
            "proxyConcurrency": max(task_count, 20),
            "browserPoolSize": 1,
            "browserMaxTabs": 1,
            "processPerTask": True,
            "uniqueProxyPerProcess": (not no_proxy),
        }); rid += 1

        tasks_input = []
        for i in range(task_count):
            t_url = f"http://{target_host}:{target_port}/task-{i}"
            item = {
                "name": f"go-bench-{i}",
                "url": t_url,
                "steps": [
                    {"action": "navigate", "value": t_url},
                    {"action": "wait", "selector": "#out", "timeout": 15000},
                    {"action": "extract", "selector": "#out", "varName": "out"},
                ],
                "priority": 5,
                "timeout": 90,
                "isolatedBrowser": True,
                "skipHistorySeed": True,
            }
            if not no_proxy:
                item["proxy"] = {
                    "server": "",
                    "geo": "US",
                    "fallback": "strict",
                    "unique": True,
                }
            tasks_input.append(item)

        t0 = time.monotonic()
        wait_res = call_mcp_tool(proc, rid, "run_batch", {
            "tasks": tasks_input,
            "uniqueProxyPerTask": (not no_proxy),
            "isolatedProcess": True,
            "waitTimeoutSec": 300,
        }); rid += 1
        t1 = time.monotonic()
        wait_inner = wait_res.get("result") if isinstance(wait_res, dict) and "result" in wait_res else wait_res
        batch_id = (wait_inner or {}).get("batchId") or ""
        batch_tasks = (wait_inner or {}).get("tasks") or []

        pids = set()
        used_proxies = set()
        verified = 0
        completed = 0
        failed = 0
        for t in batch_tasks:
            st = t.get("status")
            if st == "completed":
                completed += 1
            elif st == "failed":
                failed += 1
            pid = int(t.get("browserPid") or 0)
            if pid > 0:
                pids.add(pid)
            ap = t.get("assignedProxy") or ""
            if ap:
                used_proxies.add(ap)
            res_obj = t.get("result") or {}
            extracted = res_obj.get("extractedData") or {}
            url = t.get("url") or ""
            expected_path = "/" + url.split("/")[-1]
            if extracted.get("out") == expected_path or expected_path in extracted.values():
                verified += 1

        wall_ms = (t1 - t0) * 1000.0
        proxies_with_hits = sum(1 for p in proxies if p.hits > 0)

        cpu_user_ms = 0.0
        cpu_sys_ms = 0.0
        try:
            clk = os.sysconf(os.sysconf_names["SC_CLK_TCK"])
            with open(f"/proc/{proc.pid}/stat", "r") as sf:
                st_str = sf.read()
            fields = st_str[st_str.rfind(")") + 2 :].split()
            cpu_user_ms = round((int(fields[11]) + int(fields[13])) * 1000.0 / clk, 2)
            cpu_sys_ms = round((int(fields[12]) + int(fields[14])) * 1000.0 / clk, 2)
        except OSError:
            pass

        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        sampler.stop()

        return {
            "engine": f"go-wails-mcp (auth={with_auth})",
            "batch_id": batch_id,
            "tasks_total": task_count,
            "tasks_completed": completed,
            "tasks_failed": failed,
            "distinct_pids": len(pids),
            "distinct_proxies": len(used_proxies),
            "proxies_hit": proxies_with_hits,
            "verified_extractions": verified,
            "total_wall_ms": round(wall_ms, 2),
            "tasks_per_sec": round(completed / (wall_ms / 1000.0), 3) if wall_ms > 0 else 0.0,
            "peak_app_rss_kb": sampler.peak_app_rss_kb,
            "peak_chrome_tree_rss_kb": sampler.peak_chrome_rss_kb,
            "peak_total_rss_kb": sampler.peak_total_rss_kb,
            "cpu_user_ms": cpu_user_ms,
            "cpu_sys_ms": cpu_sys_ms,
            "err_tail": proc.stderr.read().decode("utf-8", errors="replace")[-1000:],
        }
    finally:
        sampler.stop()
        if proc.poll() is None:
            proc.kill()
        for p in proxies:
            p.close()
        srv.shutdown()
        srv.server_close()


def bench_native_cli(
    label: str,
    bin_path: str,
    task_count: int,
    launch_slots: int,
    with_auth: bool,
    headless: bool,
    data_dir: str,
    no_proxy: bool = False,
) -> Dict[str, Any]:
    srv_ports: List[int] = []
    srv, _, target_host, _ = start_target_http_server(srv_ports)
    target_port = srv_ports[0]

    proxies: List[CountingHttpProxy] = []
    proxy_specs: List[Dict[str, Any]] = []
    os.makedirs(data_dir, exist_ok=True)
    proxy_file = None
    if not no_proxy:
        for i in range(task_count):
            u = f"u{i}" if with_auth else ""
            pw = f"p{i}" if with_auth else ""
            p = CountingHttpProxy(u, pw)
            proxies.append(p)
            proxy_specs.append({
                "server": f"127.0.0.1:{p.port}",
                "protocol": "http",
                "username": u,
                "password": pw,
                "geo": "US",
            })
        proxy_file = os.path.join(data_dir, "bench_proxies.json")
        with open(proxy_file, "w") as f:
            json.dump(proxy_specs, f)

    cmd = [
        bin_path,
        "--data-dir", data_dir,
        "bench",
        "--tasks", str(task_count),
        "--launch-slots", str(launch_slots),
        "--url-base", f"http://{target_host}:{target_port}/task-",
        "--json",
    ]
    if proxy_file is not None:
        cmd.extend(["--proxies-file", proxy_file])
    if headless:
        cmd.append("--headless")

    env = os.environ.copy()
    env["PATH"] = f"/opt/google/chrome:{env.get('PATH', '')}"
    proc = subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env)
    sampler = ProcSampler(proc.pid)
    try:
        out_b, err_b = proc.communicate(timeout=300)
    finally:
        sampler.stop()
        for p in proxies:
            p.close()
        srv.shutdown()
        srv.server_close()

    proxies_with_hits = sum(1 for p in proxies if p.hits > 0)
    if proc.returncode != 0:
        raise RuntimeError(
            f"{label} bench exited {proc.returncode}: {err_b.decode('utf-8', errors='replace')}"
        )
    data = json.loads(out_b.decode("utf-8"))
    data["proxies_hit"] = proxies_with_hits
    data["proc_sampler_peak_app_rss_kb"] = sampler.peak_app_rss_kb
    data["proc_sampler_peak_chrome_tree_rss_kb"] = sampler.peak_chrome_rss_kb
    data["proc_sampler_peak_total_rss_kb"] = sampler.peak_total_rss_kb
    data["peak_app_rss_kb"] = max(int(data.get("peak_app_rss_kb", 0)), sampler.peak_app_rss_kb)
    data["peak_chrome_tree_rss_kb"] = max(int(data.get("peak_chrome_tree_rss_kb", 0)), sampler.peak_chrome_rss_kb)
    data["peak_total_rss_kb"] = max(int(data.get("peak_total_rss_kb", 0)), sampler.peak_total_rss_kb)
    return data


def probe_go_gui(go_bin: str, hold_sec: float = 5.0) -> Dict[str, Any]:
    tmp_home = tempfile.mkdtemp(prefix="fp_go_gui_")
    env = os.environ.copy()
    env["HOME"] = tmp_home
    t0 = time.monotonic()
    proc = subprocess.Popen(
        [go_bin],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        env=env,
    )
    time.sleep(hold_sec)
    app_rss, chrome_rss, child_rss, _ = read_proc_tree_metrics(proc.pid)
    # Collect any WebKit subprocesses spawned via bwrap/systemd/dbus in the session too
    webkit_rss_kb = 0
    webkit_names: List[str] = []
    for entry in os.listdir("/proc"):
        if not entry.isdigit():
            continue
        try:
            with open(f"/proc/{entry}/comm", "r") as f:
                comm = f.read().strip()
            if "webkit" in comm.lower():
                with open(f"/proc/{entry}/status", "r") as sf:
                    for line in sf:
                        if line.startswith("VmRSS:"):
                            webkit_rss_kb += int(line.split()[1])
                            webkit_names.append(comm)
                            break
        except OSError:
            continue

    xwin = subprocess.run(["xwininfo", "-tree", "-root"], capture_output=True, text=True, check=False)
    has_x_window = "flowpilot" in xwin.stdout.lower()
    alive = proc.poll() is None
    proc.terminate()
    try:
        out_b, err_b = proc.communicate(timeout=3)
    except subprocess.TimeoutExpired:
        proc.kill()
        out_b, err_b = proc.communicate()
    shutil.rmtree(tmp_home, ignore_errors=True)
    return {
        "engine": "go-wails-gui",
        "binary_bytes": os.path.getsize(go_bin),
        "process_alive": alive,
        "x11_window_mapped": has_x_window,
        "xwin_lines": [l.strip() for l in xwin.stdout.splitlines() if "flowpilot" in l.lower() or "wails" in l.lower() or "0x" in l][:10],
        "idle_app_rss_kb": app_rss,
        "idle_descendant_rss_kb": child_rss,
        "idle_webkit_rss_kb": webkit_rss_kb,
        "webkit_procs": webkit_names,
        "idle_total_rss_kb": app_rss + max(child_rss, webkit_rss_kb),
        "probe_hold_ms": round((time.monotonic() - t0) * 1000.0, 1),
        "stderr_tail": err_b.decode("utf-8", errors="replace")[-400:],
    }


def probe_native_gui(label: str, bin_path: str, hold_ms: int = 2000) -> Dict[str, Any]:
    tmp_dir = tempfile.mkdtemp(prefix=f"fp_{label}_gui_")
    res = subprocess.run(
        [bin_path, "--data-dir", tmp_dir, "gui-probe", "--hold-ms", str(hold_ms)],
        capture_output=True,
        text=True,
        timeout=30,
        check=False,
    )
    shutil.rmtree(tmp_dir, ignore_errors=True)
    if res.returncode != 0:
        raise RuntimeError(f"{label} gui-probe failed ({res.returncode}): {res.stderr}")
    data = json.loads(res.stdout)
    data["binary_bytes"] = os.path.getsize(bin_path)
    return data


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--mode", choices=["go-gui", "go-bench", "native-gui", "native-bench"], required=True)
    ap.add_argument("--bin", required=True)
    ap.add_argument("--label", default="native")
    ap.add_argument("--tasks", type=int, default=10)
    ap.add_argument("--launch-slots", type=int, default=8)
    ap.add_argument("--auth", action="store_true")
    ap.add_argument("--no-proxy", action="store_true")
    ap.add_argument("--headless", action="store_true")
    ap.add_argument("--hold-ms", type=int, default=2000)
    args = ap.parse_args()

    if args.mode == "go-gui":
        out = probe_go_gui(args.bin, hold_sec=args.hold_ms / 1000.0)
    elif args.mode == "native-gui":
        out = probe_native_gui(args.label, args.bin, hold_ms=args.hold_ms)
    elif args.mode == "go-bench":
        d = tempfile.mkdtemp(prefix="fp_go_bench_")
        try:
            out = bench_go_parallel(args.bin, args.tasks, args.launch_slots, args.auth, args.headless, d, args.no_proxy)
        finally:
            shutil.rmtree(d, ignore_errors=True)
    else:
        d = tempfile.mkdtemp(prefix=f"fp_{args.label}_bench_")
        try:
            out = bench_native_cli(args.label, args.bin, args.tasks, args.launch_slots, args.auth, args.headless, d, args.no_proxy)
        finally:
            shutil.rmtree(d, ignore_errors=True)

    print(json.dumps(out, indent=2))


if __name__ == "__main__":
    main()
