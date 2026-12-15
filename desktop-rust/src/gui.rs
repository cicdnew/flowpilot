use crate::models::{ProxyEntry, TaskProxySpec, TaskSpec, TaskStep};
use crate::proc_metrics::read_process_tree_snapshot;
use crate::queue::FlowEngine;
use anyhow::{anyhow, Result};
use chrono::Utc;
use serde::Serialize;
use std::ffi::{CStr, CString};
use std::os::raw::{c_char, c_int, c_ulong, c_void};
use std::path::Path;
use std::sync::Arc;
use uuid::Uuid;

#[repr(C)]
pub struct FpGuiConfig {
    pub queue_concurrency: c_int,
    pub chrome_launch_slots: c_int,
    pub process_per_task: c_int,
    pub unique_proxy_per_process: c_int,
    pub headless: c_int,
    pub lean_flags: c_int,
    pub skip_history_seed: c_int,
}

#[repr(C)]
pub struct FpGuiCallbacks {
    pub get_tasks_json: extern "C" fn(*mut c_void) -> *mut c_char,
    pub get_proxies_json: extern "C" fn(*mut c_void) -> *mut c_char,
    pub get_metrics_json: extern "C" fn(*mut c_void) -> *mut c_char,
    pub get_config: extern "C" fn(*mut c_void, *mut FpGuiConfig) -> c_int,
    pub save_config: extern "C" fn(*mut c_void, *const FpGuiConfig) -> c_int,
    pub launch_batch: extern "C" fn(
        *mut c_void,
        *const c_char,
        c_int,
        *const c_char,
        c_int,
        c_int,
        c_int,
        c_int,
        *mut c_char,
        usize,
    ) -> c_int,
    pub bulk_add_proxies: extern "C" fn(*mut c_void, *const c_char, *mut c_char, usize) -> c_int,
    pub check_proxies_health: extern "C" fn(*mut c_void, *mut c_char, usize) -> c_int,
    pub clear_tasks: extern "C" fn(*mut c_void) -> c_int,
    pub run_microbench: extern "C" fn(*mut c_void, c_int) -> *mut c_char,
    pub free_str: extern "C" fn(*mut c_char),
}

#[repr(C)]
pub struct FpGtkProbeResult {
    pub ok: c_int,
    pub xid: c_ulong,
    pub rss_kb: libc::c_long,
    pub vm_kb: libc::c_long,
    pub threads: c_int,
    pub startup_ms: f64,
    pub error: [c_char; 256],
}

#[derive(Debug, Serialize)]
pub struct GuiProbeOutput {
    pub engine: String,
    pub ok: bool,
    pub x11_window_mapped: bool,
    pub xid: String,
    pub startup_ms: f64,
    pub idle_rss_kb: i64,
    pub idle_vm_kb: i64,
    pub threads: i32,
    pub error: String,
}

extern "C" {
    fn fp_gtk_run_desktop(
        app_title: *const c_char,
        data_dir: *const c_char,
        callbacks: *const FpGuiCallbacks,
        user_data: *mut c_void,
        auto_close_ms: c_int,
        probe_out: *mut FpGtkProbeResult,
    ) -> c_int;
}

struct GuiCtx {
    engine: Arc<FlowEngine>,
    rt: tokio::runtime::Handle,
}

fn to_c_alloc(s: &str) -> *mut c_char {
    let cs = CString::new(s).unwrap_or_else(|_| CString::new("{}").unwrap());
    cs.into_raw()
}

extern "C" fn cb_free_str(p: *mut c_char) {
    if !p.is_null() {
        unsafe { drop(CString::from_raw(p)) };
    }
}

extern "C" fn cb_get_tasks_json(ud: *mut c_void) -> *mut c_char {
    let ctx = unsafe { &*(ud as *const GuiCtx) };
    let txt = ctx.engine.db.query_tasks_json(200).unwrap_or_else(|_| "[]".into());
    to_c_alloc(&txt)
}

extern "C" fn cb_get_proxies_json(ud: *mut c_void) -> *mut c_char {
    let ctx = unsafe { &*(ud as *const GuiCtx) };
    let list = ctx.engine.proxies.snapshot();
    let masked: Vec<_> = list
        .iter()
        .map(|p| {
            serde_json::json!({
                "id": p.id,
                "server": p.server,
                "protocol": p.protocol,
                "auth_masked": p.masked_auth(),
                "geo": p.geo,
                "status": p.status,
                "total_used": p.total_used,
            })
        })
        .collect();
    to_c_alloc(&serde_json::to_string(&masked).unwrap_or_else(|_| "[]".into()))
}

extern "C" fn cb_get_metrics_json(ud: *mut c_void) -> *mut c_char {
    let ctx = unsafe { &*(ud as *const GuiCtx) };
    let snap = read_process_tree_snapshot(std::process::id());
    let summary_str = ctx.engine.db.summary_json().unwrap_or_else(|_| "{}".into());
    let mut val: serde_json::Value =
        serde_json::from_str(&summary_str).unwrap_or_else(|_| serde_json::json!({}));
    if let Some(obj) = val.as_object_mut() {
        obj.insert(
            "chrome_rss_mb".into(),
            serde_json::json!(format!("{:.1}", snap.chrome_tree_rss_kb as f64 / 1024.0)),
        );
        obj.insert(
            "active_chrome".into(),
            serde_json::json!(snap.active_chrome_mains),
        );
        obj.insert(
            "app_rss_mb".into(),
            serde_json::json!(format!("{:.1}", snap.app_rss_kb as f64 / 1024.0)),
        );
    }
    to_c_alloc(&val.to_string())
}

extern "C" fn cb_get_config(ud: *mut c_void, out: *mut FpGuiConfig) -> c_int {
    let ctx = unsafe { &*(ud as *const GuiCtx) };
    let cfg = ctx.engine.config.read().unwrap().clone();
    unsafe {
        (*out).queue_concurrency = cfg.queue_concurrency as c_int;
        (*out).chrome_launch_slots = cfg.chrome_launch_slots as c_int;
        (*out).process_per_task = if cfg.process_per_task { 1 } else { 0 };
        (*out).unique_proxy_per_process = if cfg.unique_proxy_per_process { 1 } else { 0 };
        (*out).headless = if cfg.headless { 1 } else { 0 };
        (*out).lean_flags = if cfg.lean_chrome_flags { 1 } else { 0 };
        (*out).skip_history_seed = if cfg.skip_history_seed { 1 } else { 0 };
    }
    0
}

extern "C" fn cb_save_config(ud: *mut c_void, cfg_in: *const FpGuiConfig) -> c_int {
    let ctx = unsafe { &*(ud as *const GuiCtx) };
    let c = unsafe { &*cfg_in };
    let mut cfg = ctx.engine.config.write().unwrap();
    cfg.queue_concurrency = c.queue_concurrency.max(1) as usize;
    cfg.chrome_launch_slots = c.chrome_launch_slots.max(1) as usize;
    cfg.process_per_task = c.process_per_task != 0;
    cfg.unique_proxy_per_process = c.unique_proxy_per_process != 0;
    cfg.headless = c.headless != 0;
    cfg.lean_chrome_flags = c.lean_flags != 0;
    cfg.skip_history_seed = c.skip_history_seed != 0;
    0
}

fn write_err(buf: *mut c_char, cap: usize, msg: &str) {
    if buf.is_null() || cap == 0 {
        return;
    }
    let bytes = msg.as_bytes();
    let n = bytes.len().min(cap - 1);
    unsafe {
        std::ptr::copy_nonoverlapping(bytes.as_ptr(), buf as *mut u8, n);
        *buf.add(n) = 0;
    }
}

extern "C" fn cb_launch_batch(
    ud: *mut c_void,
    name_p: *const c_char,
    count: c_int,
    url_base_p: *const c_char,
    unique_proxy: c_int,
    isolated: c_int,
    launch_slots: c_int,
    headless: c_int,
    err_buf: *mut c_char,
    err_cap: usize,
) -> c_int {
    let ctx = unsafe { &*(ud as *const GuiCtx) };
    let name = unsafe { CStr::from_ptr(name_p) }.to_string_lossy().into_owned();
    let url_base = unsafe { CStr::from_ptr(url_base_p) }.to_string_lossy().into_owned();
    {
        let mut cfg = ctx.engine.config.write().unwrap();
        cfg.chrome_launch_slots = launch_slots.max(1) as usize;
        cfg.unique_proxy_per_process = unique_proxy != 0;
        cfg.process_per_task = isolated != 0;
        cfg.headless = headless != 0;
    }

    let n = count.clamp(1, 200) as usize;
    let now = Utc::now().to_rfc3339();
    let mut tasks = Vec::with_capacity(n);
    for i in 0..n {
        tasks.push(TaskSpec {
            id: format!("gui-task-{}-{}", i, Uuid::new_v4().simple()),
            name: format!("{name}-{i}"),
            url: format!("{url_base}{i}"),
            steps: vec![
                TaskStep {
                    action: "wait".into(),
                    selector: "body".into(),
                    value: String::new(),
                    timeout: 15000,
                    duration: 0,
                    name: String::new(),
                    domain: String::new(),
                    path: String::new(),
                    var_name: String::new(),
                },
                TaskStep {
                    action: "get_title".into(),
                    selector: String::new(),
                    value: String::new(),
                    timeout: 5000,
                    duration: 0,
                    name: String::new(),
                    domain: String::new(),
                    path: String::new(),
                    var_name: "title".into(),
                },
            ],
            batch_id: String::new(),
            proxy: TaskProxySpec {
                server: String::new(),
                protocol: String::new(),
                username: String::new(),
                password: String::new(),
                geo: String::new(),
                fallback: "any_healthy".into(),
                unique: unique_proxy != 0,
            },
            isolated_browser: isolated != 0,
            skip_history_seed: true,
            priority: 5,
            max_retries: 0,
            timeout_seconds: 90,
            tags: vec!["gui".into()],
            created_at: now.clone(),
        });
    }

    let engine = Arc::clone(&ctx.engine);
    ctx.rt.spawn(async move {
        let _ = engine.run_parallel_batch(&name, tasks).await;
    });
    write_err(err_buf, err_cap, "");
    0
}

extern "C" fn cb_bulk_add_proxies(
    ud: *mut c_void,
    lines_p: *const c_char,
    err_buf: *mut c_char,
    err_cap: usize,
) -> c_int {
    let ctx = unsafe { &*(ud as *const GuiCtx) };
    let text = unsafe { CStr::from_ptr(lines_p) }.to_string_lossy();
    let mut list = Vec::new();
    for raw in text.lines() {
        let line = raw.trim();
        if line.is_empty() {
            continue;
        }
        let (proto, rest) = line.split_once("://").unwrap_or(("http", line));
        let (user, pass, hostport) = if let Some((creds, hp)) = rest.split_once('@') {
            let (u, pw) = creds.split_once(':').unwrap_or((creds, ""));
            (u.to_string(), pw.to_string(), hp.to_string())
        } else {
            (String::new(), String::new(), rest.to_string())
        };
        list.push(ProxyEntry {
            id: Uuid::new_v4().to_string(),
            server: hostport,
            protocol: proto.to_string(),
            username: user,
            password: pass,
            geo: "US".into(),
            status: "healthy".into(),
            latency_ms: 0,
            success_rate: 1.0,
            total_used: 0,
            max_rpm: 0,
        });
    }
    if let Err(e) = ctx.engine.upsert_proxies(&list) {
        write_err(err_buf, err_cap, &e.to_string());
        return -1;
    }
    0
}

extern "C" fn cb_check_proxies_health(
    ud: *mut c_void,
    err_buf: *mut c_char,
    err_cap: usize,
) -> c_int {
    let ctx = unsafe { &*(ud as *const GuiCtx) };
    let engine = Arc::clone(&ctx.engine);
    let res = ctx.rt.block_on(async move { engine.check_all_proxies_health().await });
    if let Err(e) = res {
        write_err(err_buf, err_cap, &e.to_string());
        return -1;
    }
    0
}

extern "C" fn cb_clear_tasks(ud: *mut c_void) -> c_int {
    let ctx = unsafe { &*(ud as *const GuiCtx) };
    if ctx.engine.db.clear_tasks().is_err() {
        -1
    } else {
        0
    }
}

extern "C" fn cb_run_microbench(ud: *mut c_void, count: c_int) -> *mut c_char {
    let ctx = unsafe { &*(ud as *const GuiCtx) };
    let res = ctx.engine.run_microbench(count.max(10) as usize, 50);
    let txt = match res {
        Ok(r) => serde_json::to_string_pretty(&r).unwrap_or_else(|_| "{}".into()),
        Err(e) => format!("{{\"error\":\"{e}\"}}"),
    };
    to_c_alloc(&txt)
}

pub fn run_desktop_gui(
    engine: Arc<FlowEngine>,
    rt: tokio::runtime::Handle,
    data_dir: &Path,
    auto_close_ms: i32,
) -> Result<GuiProbeOutput> {
    let mut ctx = Box::new(GuiCtx { engine, rt });
    let cb = FpGuiCallbacks {
        get_tasks_json: cb_get_tasks_json,
        get_proxies_json: cb_get_proxies_json,
        get_metrics_json: cb_get_metrics_json,
        get_config: cb_get_config,
        save_config: cb_save_config,
        launch_batch: cb_launch_batch,
        bulk_add_proxies: cb_bulk_add_proxies,
        check_proxies_health: cb_check_proxies_health,
        clear_tasks: cb_clear_tasks,
        run_microbench: cb_run_microbench,
        free_str: cb_free_str,
    };
    let c_title = CString::new("FlowPilot — Rust Native Engine (GTK3)")?;
    let c_dir = CString::new(data_dir.to_string_lossy().as_bytes())?;
    let mut probe = FpGtkProbeResult {
        ok: 0,
        xid: 0,
        rss_kb: 0,
        vm_kb: 0,
        threads: 0,
        startup_ms: 0.0,
        error: [0; 256],
    };

    let rc = unsafe {
        fp_gtk_run_desktop(
            c_title.as_ptr(),
            c_dir.as_ptr(),
            &cb,
            (&mut *ctx as *mut GuiCtx) as *mut c_void,
            auto_close_ms,
            &mut probe,
        )
    };
    if rc != 0 && auto_close_ms == 0 {
        let err_s = unsafe { CStr::from_ptr(probe.error.as_ptr()) }.to_string_lossy();
        return Err(anyhow!("GTK3 launch failed: {err_s}"));
    }

    let err_s = unsafe { CStr::from_ptr(probe.error.as_ptr()) }
        .to_string_lossy()
        .into_owned();
    Ok(GuiProbeOutput {
        engine: "rust-gtk3-gui".into(),
        ok: probe.ok != 0,
        x11_window_mapped: probe.xid != 0,
        xid: format!("0x{:x}", probe.xid),
        startup_ms: (probe.startup_ms * 100.0).round() / 100.0,
        idle_rss_kb: probe.rss_kb,
        idle_vm_kb: probe.vm_kb,
        threads: probe.threads,
        error: err_s,
    })
}
