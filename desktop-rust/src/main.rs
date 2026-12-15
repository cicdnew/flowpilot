mod cdp;
mod crypto;
mod db;
mod gui;
mod models;
mod proc_metrics;
mod proxy;
mod queue;

use anyhow::Result;
use chrono::Utc;
use clap::{Parser, Subcommand};
use models::{ProxyEntry, RuntimeConfig, TaskProxySpec, TaskSpec, TaskStep};
use queue::FlowEngine;
use serde::Deserialize;
use std::path::PathBuf;
use uuid::Uuid;

#[derive(Parser)]
#[command(name = "flowpilot-rust", about = "High-performance native Rust FlowPilot runtime & GTK3 desktop")]
struct Cli {
    #[arg(long, default_value = "")]
    data_dir: String,

    #[command(subcommand)]
    cmd: Option<Cmd>,
}

#[derive(Subcommand)]
enum Cmd {
    /// Launch full GTK3 window, measure X11 map time & idle RSS, then exit
    GuiProbe {
        #[arg(long, default_value_t = 2000)]
        hold_ms: i32,
    },
    /// Run parallel real Chrome + unique proxy benchmark batch
    Bench {
        #[arg(long, default_value_t = 10)]
        tasks: usize,
        #[arg(long, default_value_t = 8)]
        launch_slots: usize,
        #[arg(long)]
        url_base: String,
        #[arg(long)]
        proxies_file: Option<PathBuf>,
        #[arg(long, default_value_t = false)]
        headless: bool,
        #[arg(long, default_value_t = false)]
        json: bool,
    },
    /// Run pure SQLite + priority queue + unique proxy lease microbenchmark
    Microbench {
        #[arg(long, default_value_t = 1000)]
        tasks: usize,
        #[arg(long, default_value_t = 100)]
        proxies: usize,
        #[arg(long, default_value_t = false)]
        json: bool,
    },
}

#[derive(Deserialize)]
struct ProxyFileSpec {
    server: String,
    #[serde(default = "default_http")]
    protocol: String,
    #[serde(default)]
    username: String,
    #[serde(default)]
    password: String,
    #[serde(default = "default_geo")]
    geo: String,
}

fn default_http() -> String {
    "http".into()
}
fn default_geo() -> String {
    "US".into()
}

fn resolve_data_dir(arg: &str) -> PathBuf {
    if !arg.is_empty() {
        return PathBuf::from(arg);
    }
    if let Ok(env_dir) = std::env::var("FLOWPILOT_DATA_DIR") {
        if !env_dir.is_empty() {
            return PathBuf::from(env_dir);
        }
    }
    let home = std::env::var("HOME").unwrap_or_else(|_| "/tmp".into());
    PathBuf::from(home).join(".flowpilot")
}

fn main() -> Result<()> {
    let cli = Cli::parse();
    let data_dir = resolve_data_dir(&cli.data_dir);
    let rt = tokio::runtime::Builder::new_multi_thread()
        .enable_all()
        .build()?;

    let mut cfg = RuntimeConfig::default();
    if let Cmd::Bench { launch_slots, headless, .. } = &cli.cmd.as_ref().unwrap_or(&Cmd::GuiProbe { hold_ms: 0 }) {
        let _ = (launch_slots, headless);
    }

    match cli.cmd {
        None => {
            let engine = FlowEngine::open(&data_dir, cfg)?;
            gui::run_desktop_gui(engine, rt.handle().clone(), &data_dir, 0)?;
        }
        Some(Cmd::GuiProbe { hold_ms }) => {
            let engine = FlowEngine::open(&data_dir, cfg)?;
            let out = gui::run_desktop_gui(engine, rt.handle().clone(), &data_dir, hold_ms)?;
            println!("{}", serde_json::to_string_pretty(&out)?);
            if !out.ok {
                std::process::exit(1);
            }
        }
        Some(Cmd::Microbench { tasks, proxies, json }) => {
            let engine = FlowEngine::open(&data_dir, cfg)?;
            let rep = engine.run_microbench(tasks, proxies)?;
            if json {
                println!("{}", serde_json::to_string_pretty(&rep)?);
            } else {
                println!(
                    "Rust Microbench: tasks={} proxies={} db_batch_ms={:.2} queue_lease_ms={:.2} leases/s={:.0} rss_kb={}",
                    rep.tasks, rep.proxies, rep.db_batch_insert_ms, rep.queue_proxy_lease_ms, rep.leases_per_sec, rep.rss_kb
                );
            }
        }
        Some(Cmd::Bench {
            tasks,
            launch_slots,
            url_base,
            proxies_file,
            headless,
            json,
        }) => {
            let has_proxies = proxies_file.is_some();
            cfg.chrome_launch_slots = launch_slots.max(1);
            cfg.headless = headless;
            cfg.process_per_task = true;
            cfg.unique_proxy_per_process = has_proxies;

            let engine = FlowEngine::open(&data_dir, cfg)?;
            if let Some(pf) = proxies_file {
                let raw = std::fs::read_to_string(&pf)?;
                let specs: Vec<ProxyFileSpec> = serde_json::from_str(&raw)?;
                let entries: Vec<ProxyEntry> = specs
                    .into_iter()
                    .enumerate()
                    .map(|(i, s)| ProxyEntry {
                        id: format!("bench-proxy-{i}"),
                        server: s.server,
                        protocol: s.protocol,
                        username: s.username,
                        password: s.password,
                        geo: s.geo,
                        status: "healthy".into(),
                        latency_ms: 1,
                        success_rate: 1.0,
                        total_used: 0,
                        max_rpm: 0,
                    })
                    .collect();
                engine.upsert_proxies(&entries)?;
            }

            let now = Utc::now().to_rfc3339();
            let mut batch = Vec::with_capacity(tasks);
            for i in 0..tasks {
                batch.push(TaskSpec {
                    id: format!("rust-bench-{i}-{}", Uuid::new_v4().simple()),
                    name: format!("rust-bench-{i}"),
                    url: format!("{url_base}{i}"),
                    steps: vec![
                        TaskStep {
                            action: "wait".into(),
                            selector: "#out".into(),
                            value: String::new(),
                            timeout: 15000,
                            duration: 0,
                            name: String::new(),
                            domain: String::new(),
                            path: String::new(),
                            var_name: String::new(),
                        },
                        TaskStep {
                            action: "extract".into(),
                            selector: "#out".into(),
                            value: String::new(),
                            timeout: 5000,
                            duration: 0,
                            name: String::new(),
                            domain: String::new(),
                            path: String::new(),
                            var_name: "out".into(),
                        },
                    ],
                    batch_id: String::new(),
                    proxy: TaskProxySpec {
                        server: String::new(),
                        protocol: String::new(),
                        username: String::new(),
                        password: String::new(),
                        geo: if has_proxies { "US".into() } else { String::new() },
                        fallback: if has_proxies { "strict".into() } else { "direct".into() },
                        unique: engine.config.read().unwrap().unique_proxy_per_process,
                    },
                    isolated_browser: true,
                    skip_history_seed: true,
                    priority: 5,
                    max_retries: 0,
                    timeout_seconds: 90,
                    tags: vec!["bench".into()],
                    created_at: now.clone(),
                });
            }

            let rep = rt.block_on(async { engine.run_parallel_batch("bench", batch).await })?;
            if json {
                println!("{}", serde_json::to_string_pretty(&rep)?);
            } else {
                println!(
                    "Rust Bench: completed={}/{} pids={} proxies={} wall_ms={:.1} peak_app_kb={} peak_chrome_kb={}",
                    rep.tasks_completed,
                    rep.tasks_total,
                    rep.distinct_pids,
                    rep.distinct_proxies,
                    rep.total_wall_ms,
                    rep.peak_app_rss_kb,
                    rep.peak_chrome_tree_rss_kb
                );
            }
        }
    }

    Ok(())
}
