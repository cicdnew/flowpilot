use crate::cdp::{run_chrome_task, ChromeLaunchOpts};
use crate::db::Database;
use crate::models::{BenchReport, ProxyEntry, RuntimeConfig, TaskOutcome, TaskProxySpec, TaskSpec, TaskStep};
use crate::proc_metrics::{read_process_tree_snapshot, read_self_cpu_ms};
use crate::proxy::{check_proxies_health_parallel, start_zero_auth_tunnel, ProxyLeaseManager};
use anyhow::{anyhow, Result};
use chrono::Utc;
use serde::Serialize;
use serde_json::{json, Value};
use std::collections::HashSet;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, RwLock};
use std::time::{Duration, Instant};
use tokio::sync::Semaphore;
use tokio::task::JoinSet;
use uuid::Uuid;

pub struct FlowEngine {
    pub db: Arc<Database>,
    pub proxies: ProxyLeaseManager,
    pub config: RwLock<RuntimeConfig>,
    pub peak_app_rss_kb: AtomicU64,
    pub peak_chrome_rss_kb: AtomicU64,
}

#[derive(Debug, Clone, Serialize)]
pub struct MicroBenchReport {
    pub engine: String,
    pub tasks: usize,
    pub proxies: usize,
    pub db_batch_insert_ms: f64,
    pub queue_proxy_lease_ms: f64,
    pub leases_per_sec: f64,
    pub rss_kb: u64,
}

impl FlowEngine {
    pub fn open(data_dir: &std::path::Path, cfg: RuntimeConfig) -> Result<Arc<Self>> {
        let db = Arc::new(Database::open(data_dir)?);
        let initial_proxies = db.list_proxies_decrypted().unwrap_or_default();
        let proxies = ProxyLeaseManager::new(initial_proxies);
        Ok(Arc::new(Self {
            db,
            proxies,
            config: RwLock::new(cfg),
            peak_app_rss_kb: AtomicU64::new(0),
            peak_chrome_rss_kb: AtomicU64::new(0),
        }))
    }

    pub fn reload_proxies(&self) -> Result<Vec<ProxyEntry>> {
        let list = self.db.list_proxies_decrypted()?;
        self.proxies.reload(list.clone());
        Ok(list)
    }

    pub fn upsert_proxies(&self, entries: &[ProxyEntry]) -> Result<()> {
        let now = Utc::now().to_rfc3339();
        self.db.upsert_proxies_batch(entries, &now)?;
        self.reload_proxies()?;
        Ok(())
    }

    pub async fn check_all_proxies_health(&self) -> Result<usize> {
        let list = self.db.list_proxies_decrypted()?;
        let results = check_proxies_health_parallel(list).await;
        let now = Utc::now().to_rfc3339();
        let mut healthy = 0usize;
        for (id, status, lat) in results {
            if status == "healthy" {
                healthy += 1;
            }
            let _ = self.db.update_proxy_health(&id, &status, lat, &now);
        }
        self.reload_proxies()?;
        Ok(healthy)
    }

    pub async fn run_parallel_batch(
        self: &Arc<Self>,
        batch_name: &str,
        mut tasks: Vec<TaskSpec>,
    ) -> Result<BenchReport> {
        let cfg = self.config.read().unwrap().clone();
        let batch_id = Uuid::new_v4().to_string();
        let created_at = Utc::now().to_rfc3339();

        // Sort priority DESC without allocating extra runtime worker stagger
        tasks.sort_by(|a, b| b.priority.cmp(&a.priority).then_with(|| a.created_at.cmp(&b.created_at)));

        let tasks_total = tasks.len();
        self.db
            .insert_batch_tasks(&batch_id, batch_name, &tasks, &created_at)?;

        let self_pid = std::process::id();
        let (cpu_u0, cpu_s0) = read_self_cpu_ms();
        let peak_app = Arc::new(AtomicU64::new(0));
        let peak_chrome = Arc::new(AtomicU64::new(0));
        let peak_total = Arc::new(AtomicU64::new(0));
        let stop_sampler = Arc::new(tokio::sync::watch::channel(false));

        let sampler_task = {
            let peak_app = Arc::clone(&peak_app);
            let peak_chrome = Arc::clone(&peak_chrome);
            let peak_total = Arc::clone(&peak_total);
            let mut rx = stop_sampler.1.clone();
            tokio::spawn(async move {
                loop {
                    let snap = read_process_tree_snapshot(self_pid);
                    peak_app.fetch_max(snap.app_rss_kb, Ordering::Relaxed);
                    peak_chrome.fetch_max(snap.chrome_tree_rss_kb, Ordering::Relaxed);
                    peak_total.fetch_max(snap.app_rss_kb + snap.chrome_tree_rss_kb, Ordering::Relaxed);
                    if *rx.borrow() {
                        break;
                    }
                    tokio::select! {
                        _ = rx.changed() => break,
                        _ = tokio::time::sleep(Duration::from_millis(40)) => {}
                    }
                }
            })
        };

        let launch_sem = Arc::new(Semaphore::new(cfg.chrome_launch_slots.max(1)));
        let t_wall_start = Instant::now();
        let mut join_set = JoinSet::new();

        for task in tasks {
            let engine = Arc::clone(self);
            let sem = Arc::clone(&launch_sem);
            let cfg_cl = cfg.clone();
            let batch_id_cl = batch_id.clone();

            join_set.spawn(async move {
                let _permit = sem.acquire_owned().await.expect("semaphore closed");
                engine.execute_single_task(task, &batch_id_cl, &cfg_cl).await
            });
        }

        let mut outcomes = Vec::with_capacity(tasks_total);
        while let Some(res) = join_set.join_next().await {
            match res {
                Ok(outcome) => outcomes.push(outcome),
                Err(e) => outcomes.push(TaskOutcome {
                    task_id: "panic".into(),
                    status: "failed".into(),
                    browser_pid: 0,
                    assigned_proxy: String::new(),
                    extracted: Value::Null,
                    error: format!("worker join error: {e}"),
                    launch_ms: 0,
                    total_ms: 0,
                }),
            }
        }

        let total_wall_ms = t_wall_start.elapsed().as_secs_f64() * 1000.0;
        let _ = stop_sampler.0.send(true);
        let _ = sampler_task.await;
        let (cpu_u1, cpu_s1) = read_self_cpu_ms();

        let snap_final = read_process_tree_snapshot(self_pid);
        let p_app = peak_app.load(Ordering::Relaxed).max(snap_final.app_rss_kb);
        let p_chrome = peak_chrome.load(Ordering::Relaxed);
        let p_tot = peak_total.load(Ordering::Relaxed).max(p_app);
        self.peak_app_rss_kb.fetch_max(p_app, Ordering::Relaxed);
        self.peak_chrome_rss_kb.fetch_max(p_chrome, Ordering::Relaxed);

        let mut pids = HashSet::new();
        let mut used_proxies = HashSet::new();
        let mut completed = 0usize;
        let mut failed = 0usize;
        let mut verified = 0usize;
        let mut launch_sum = 0u64;

        for o in &outcomes {
            if o.status == "completed" {
                completed += 1;
                launch_sum += o.launch_ms;
            } else {
                failed += 1;
            }
            if o.browser_pid > 0 {
                pids.insert(o.browser_pid);
            }
            if !o.assigned_proxy.is_empty() {
                used_proxies.insert(o.assigned_proxy.clone());
            }
            if !o.extracted.is_null() {
                verified += 1;
            }
        }

        Ok(BenchReport {
            engine: "rust-tokio-gtk3".into(),
            tasks_total,
            tasks_completed: completed,
            tasks_failed: failed,
            distinct_pids: pids.len(),
            distinct_proxies: used_proxies.len(),
            verified_extractions: verified,
            total_wall_ms,
            avg_launch_ms: if completed > 0 {
                launch_sum as f64 / completed as f64
            } else {
                0.0
            },
            tasks_per_sec: if total_wall_ms > 0.0 {
                completed as f64 / (total_wall_ms / 1000.0)
            } else {
                0.0
            },
            peak_app_rss_kb: p_app,
            peak_chrome_tree_rss_kb: p_chrome,
            peak_total_rss_kb: p_tot,
            cpu_user_ms: (cpu_u1 - cpu_u0).max(0.0),
            cpu_sys_ms: (cpu_s1 - cpu_s0).max(0.0),
            outcomes,
        })
    }

    async fn execute_single_task(
        &self,
        task: TaskSpec,
        batch_id: &str,
        cfg: &RuntimeConfig,
    ) -> TaskOutcome {
        let t0 = Instant::now();
        let use_unique = task.proxy.unique || cfg.unique_proxy_per_process;
        let fallback = if task.proxy.fallback.is_empty() {
            "strict"
        } else {
            task.proxy.fallback.as_str()
        };

        let mut leased_proxy: Option<ProxyEntry> = None;
        let mut tunnel = None;
        let mut assigned_label = String::new();
        let mut assigned_geo = String::new();

        let reserve_res: Result<Option<String>> = async {
            if !task.proxy.server.is_empty() {
                let entry = ProxyEntry {
                    id: format!("inline-{}", task.id),
                    server: task.proxy.server.clone(),
                    protocol: if task.proxy.protocol.is_empty() {
                        "http".into()
                    } else {
                        task.proxy.protocol.clone()
                    },
                    username: task.proxy.username.clone(),
                    password: task.proxy.password.clone(),
                    geo: task.proxy.geo.clone(),
                    status: "healthy".into(),
                    latency_ms: 0,
                    success_rate: 1.0,
                    total_used: 0,
                    max_rpm: 0,
                };
                assigned_label = entry.endpoint();
                assigned_geo = entry.geo.clone();
                if !entry.username.is_empty() || entry.protocol.eq_ignore_ascii_case("socks5") {
                    let h = start_zero_auth_tunnel(&entry).await?;
                    let arg = format!("http://127.0.0.1:{}", h.port);
                    tunnel = Some(h);
                    Ok(Some(arg))
                } else {
                    Ok(Some(entry.endpoint()))
                }
            } else if use_unique || !task.proxy.geo.is_empty() {
                match self
                    .proxies
                    .reserve_for_task(&task.id, &task.proxy.geo, fallback, use_unique)?
                {
                    Some(entry) => {
                        assigned_label = entry.endpoint();
                        assigned_geo = entry.geo.clone();
                        self.db.increment_proxy_used(&entry.id);
                        leased_proxy = Some(entry.clone());
                        // Zero-auth loopback tunnel removes CDP Fetch.enable overhead completely!
                        if !entry.username.is_empty() || entry.protocol.eq_ignore_ascii_case("socks5")
                        {
                            let h = start_zero_auth_tunnel(&entry).await?;
                            let arg = format!("http://127.0.0.1:{}", h.port);
                            tunnel = Some(h);
                            Ok(Some(arg))
                        } else {
                            Ok(Some(entry.endpoint()))
                        }
                    }
                    None => Ok(None),
                }
            } else {
                Ok(None)
            }
        }
        .await;

        let proxy_arg = match reserve_res {
            Ok(p) => p,
            Err(e) => {
                let now = Utc::now().to_rfc3339();
                let _ = self.db.update_task_terminal(
                    &task.id,
                    "failed",
                    0,
                    0,
                    &e.to_string(),
                    "",
                    &now,
                );
                return TaskOutcome {
                    task_id: task.id,
                    status: "failed".into(),
                    browser_pid: 0,
                    assigned_proxy: String::new(),
                    extracted: Value::Null,
                    error: e.to_string(),
                    launch_ms: 0,
                    total_ms: t0.elapsed().as_millis() as u64,
                };
            }
        };

        let started_at = Utc::now().to_rfc3339();
        self.db.record_event(
            &Uuid::new_v4().to_string(),
            &task.id,
            batch_id,
            "queued",
            "running",
            "",
            &started_at,
        );

        let chrome_res = run_chrome_task(
            ChromeLaunchOpts {
                task_id: &task.id,
                proxy_arg: proxy_arg.as_deref(),
                headless: cfg.headless,
                lean_flags: cfg.lean_chrome_flags,
                timeout_secs: task.timeout_seconds.max(30) as u64,
            },
            &task.url,
            &task.steps,
        )
        .await;

        if let Some(ref t) = tunnel {
            t.close();
        }
        if leased_proxy.is_some() {
            self.proxies.release_for_task(&task.id);
        }

        let completed_at = Utc::now().to_rfc3339();
        match chrome_res {
            Ok(out) => {
                let _ = self.db.update_task_running(
                    &task.id,
                    &assigned_label,
                    &assigned_geo,
                    out.pid,
                    &started_at,
                );
                let extracted_val = json!(out.extracted_data);
                let result_json = json!({
                    "taskId": task.id,
                    "success": true,
                    "extractedData": out.extracted_data,
                    "durationMs": t0.elapsed().as_millis(),
                })
                .to_string();
                let _ = self.db.update_task_terminal(
                    &task.id,
                    "completed",
                    0,
                    out.pid,
                    "",
                    &result_json,
                    &completed_at,
                );
                self.db.record_event(
                    &Uuid::new_v4().to_string(),
                    &task.id,
                    batch_id,
                    "running",
                    "completed",
                    "",
                    &completed_at,
                );
                TaskOutcome {
                    task_id: task.id,
                    status: "completed".into(),
                    browser_pid: out.pid,
                    assigned_proxy: assigned_label,
                    extracted: extracted_val,
                    error: String::new(),
                    launch_ms: out.launch_ms,
                    total_ms: t0.elapsed().as_millis() as u64,
                }
            }
            Err(e) => {
                let err_s = e.to_string();
                let _ = self.db.update_task_terminal(
                    &task.id,
                    "failed",
                    0,
                    0,
                    &err_s,
                    "",
                    &completed_at,
                );
                self.db.record_event(
                    &Uuid::new_v4().to_string(),
                    &task.id,
                    batch_id,
                    "running",
                    "failed",
                    &err_s,
                    &completed_at,
                );
                TaskOutcome {
                    task_id: task.id,
                    status: "failed".into(),
                    browser_pid: 0,
                    assigned_proxy: assigned_label,
                    extracted: Value::Null,
                    error: err_s,
                    launch_ms: 0,
                    total_ms: t0.elapsed().as_millis() as u64,
                }
            }
        }
    }

    pub fn run_microbench(&self, task_count: usize, proxy_count: usize) -> Result<MicroBenchReport> {
        let now = Utc::now().to_rfc3339();
        let mut proxies = Vec::with_capacity(proxy_count);
        for i in 0..proxy_count {
            proxies.push(ProxyEntry {
                id: format!("ub-p-{i}"),
                server: format!("127.0.0.1:{}", 20000 + i),
                protocol: "http".into(),
                username: format!("user{i}"),
                password: format!("pass{i}"),
                geo: "US".into(),
                status: "healthy".into(),
                latency_ms: 5,
                success_rate: 1.0,
                total_used: 0,
                max_rpm: 0,
            });
        }
        self.upsert_proxies(&proxies)?;

        let mut tasks = Vec::with_capacity(task_count);
        for i in 0..task_count {
            tasks.push(TaskSpec {
                id: format!("ub-t-{i}"),
                name: format!("micro-{i}"),
                url: format!("http://127.0.0.1:8080/t-{i}"),
                steps: vec![TaskStep {
                    action: "extract".into(),
                    selector: "#out".into(),
                    value: String::new(),
                    timeout: 5000,
                    duration: 0,
                    name: String::new(),
                    domain: String::new(),
                    path: String::new(),
                    var_name: "out".into(),
                }],
                batch_id: "micro-batch".into(),
                proxy: TaskProxySpec {
                    server: String::new(),
                    protocol: String::new(),
                    username: String::new(),
                    password: String::new(),
                    geo: "US".into(),
                    fallback: "strict".into(),
                    unique: true,
                },
                isolated_browser: true,
                skip_history_seed: true,
                priority: ((i % 3) * 5) as i32,
                max_retries: 0,
                timeout_seconds: 60,
                tags: vec!["micro".into()],
                created_at: now.clone(),
            });
        }

        let t_db = Instant::now();
        self.db
            .insert_batch_tasks("micro-batch", "micro", &tasks, &now)?;
        let db_batch_insert_ms = t_db.elapsed().as_secs_f64() * 1000.0;

        // Sort priority queue and cycle exclusive unique proxy leases in memory
        let t_q = Instant::now();
        tasks.sort_by(|a, b| b.priority.cmp(&a.priority));
        let mgr = &self.proxies;
        let chunk = proxy_count.max(1);
        for group in tasks.chunks(chunk) {
            for t in group {
                let _ = mgr
                    .reserve_for_task(&t.id, "US", "strict", true)
                    .map_err(|e| anyhow!("reserve error: {e}"))?;
            }
            for t in group {
                mgr.release_for_task(&t.id);
            }
        }
        let queue_proxy_lease_ms = t_q.elapsed().as_secs_f64() * 1000.0;
        let (rss_kb, _, _) = crate::proc_metrics::read_self_rss_threads();

        Ok(MicroBenchReport {
            engine: "rust-tokio-libsqlite3".into(),
            tasks: task_count,
            proxies: proxy_count,
            db_batch_insert_ms,
            queue_proxy_lease_ms,
            leases_per_sec: if queue_proxy_lease_ms > 0.0 {
                task_count as f64 / (queue_proxy_lease_ms / 1000.0)
            } else {
                0.0
            },
            rss_kb,
        })
    }
}
