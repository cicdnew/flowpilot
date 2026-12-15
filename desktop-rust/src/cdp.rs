use crate::models::TaskStep;
use anyhow::{anyhow, Context, Result};
use futures_util::{SinkExt, StreamExt};
use serde_json::{json, Value};
use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::atomic::{AtomicI64, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::io::{AsyncBufReadExt, BufReader};
use tokio::process::{Child, Command};
use tokio::sync::{oneshot, Mutex};
use tokio_tungstenite::connect_async;
use tokio_tungstenite::tungstenite::Message;
use uuid::Uuid;

pub fn resolve_chrome_binary() -> Result<String> {
    if let Ok(p) = std::env::var("FLOWPILOT_CHROME_BIN") {
        if !p.is_empty() && Path::new(&p).exists() {
            return Ok(p);
        }
    }
    let candidates = [
        "/opt/google/chrome/google-chrome",
        "/usr/bin/google-chrome",
        "/usr/bin/chromium",
        "/usr/bin/chromium-browser",
    ];
    for c in candidates {
        if Path::new(c).exists() {
            return Ok(c.to_string());
        }
    }
    if let Ok(path_env) = std::env::var("PATH") {
        for dir in path_env.split(':') {
            for bin in ["google-chrome", "chromium", "chromium-browser"] {
                let p = Path::new(dir).join(bin);
                if p.exists() {
                    return Ok(p.to_string_lossy().into_owned());
                }
            }
        }
    }
    Err(anyhow!("Chrome/Chromium executable not found"))
}

pub struct ChromeLaunchOpts<'a> {
    pub task_id: &'a str,
    pub proxy_arg: Option<&'a str>,
    pub headless: bool,
    pub lean_flags: bool,
    pub timeout_secs: u64,
}

struct CdpClient {
    next_id: AtomicI64,
    pending: Arc<Mutex<HashMap<i64, oneshot::Sender<Result<Value>>>>>,
    ws_tx: Mutex<futures_util::stream::SplitSink<tokio_tungstenite::WebSocketStream<tokio_tungstenite::MaybeTlsStream<tokio::net::TcpStream>>, Message>>,
    _reader_handle: tokio::task::JoinHandle<()>,
}

impl CdpClient {
    async fn connect(ws_url: &str) -> Result<Arc<Self>> {
        let (ws_stream, _) = connect_async(ws_url)
            .await
            .with_context(|| format!("connect CDP websocket {ws_url}"))?;
        let (sink, mut stream) = ws_stream.split();
        let pending: Arc<Mutex<HashMap<i64, oneshot::Sender<Result<Value>>>>> =
            Arc::new(Mutex::new(HashMap::new()));
        let pending_clone = Arc::clone(&pending);

        let reader = tokio::spawn(async move {
            while let Some(msg) = stream.next().await {
                let Ok(Message::Text(txt)) = msg else { continue };
                let Ok(val) = serde_json::from_str::<Value>(&txt) else { continue };
                if let Some(id) = val.get("id").and_then(|v| v.as_i64()) {
                    let tx = {
                        let mut map = pending_clone.lock().await;
                        map.remove(&id)
                    };
                    if let Some(tx) = tx {
                        if let Some(err) = val.get("error") {
                            let _ = tx.send(Err(anyhow!("CDP error: {err}")));
                        } else {
                            let _ = tx.send(Ok(val.get("result").cloned().unwrap_or(Value::Null)));
                        }
                    }
                }
            }
            let mut map = pending_clone.lock().await;
            for (_, tx) in map.drain() {
                let _ = tx.send(Err(anyhow!("CDP connection closed")));
            }
        });

        Ok(Arc::new(Self {
            next_id: AtomicI64::new(1),
            pending,
            ws_tx: Mutex::new(sink),
            _reader_handle: reader,
        }))
    }

    async fn call(&self, session_id: Option<&str>, method: &str, params: Value) -> Result<Value> {
        let id = self.next_id.fetch_add(1, Ordering::Relaxed);
        let (tx, rx) = oneshot::channel();
        {
            let mut map = self.pending.lock().await;
            map.insert(id, tx);
        }
        let mut req = json!({
            "id": id,
            "method": method,
            "params": params,
        });
        if let Some(sid) = session_id {
            req["sessionId"] = json!(sid);
        }
        let payload = req.to_string();
        {
            let mut sink = self.ws_tx.lock().await;
            sink.send(Message::Text(payload)).await?;
        }
        match tokio::time::timeout(Duration::from_secs(30), rx).await {
            Ok(Ok(r)) => r,
            Ok(Err(_)) => Err(anyhow!("CDP waiter dropped for {method}")),
            Err(_) => {
                let mut map = self.pending.lock().await;
                map.remove(&id);
                Err(anyhow!("CDP timeout on {method}"))
            }
        }
    }

    async fn eval_str(&self, session_id: &str, expr: &str) -> Result<Value> {
        let res = self
            .call(
                Some(session_id),
                "Runtime.evaluate",
                json!({
                    "expression": expr,
                    "returnByValue": true,
                    "awaitPromise": true,
                }),
            )
            .await?;
        if let Some(ex) = res.get("exceptionDetails") {
            return Err(anyhow!("JS exception: {ex}"));
        }
        Ok(res
            .get("result")
            .and_then(|r| r.get("value"))
            .cloned()
            .unwrap_or(Value::Null))
    }
}

pub struct ChromeExecutionOutput {
    pub pid: i32,
    pub launch_ms: u64,
    pub extracted_data: HashMap<String, Value>,
}

async fn read_ws_url_from_child(child: &mut Child, user_data_dir: &Path) -> Result<String> {
    let stderr = child.stderr.take().ok_or_else(|| anyhow!("missing child stderr"))?;
    let mut reader = BufReader::new(stderr).lines();
    let deadline = Instant::now() + Duration::from_secs(45);
    let active_port_path = user_data_dir.join("DevToolsActivePort");

    let mut stderr_tail = Vec::<String>::new();

    loop {
        if Instant::now() >= deadline {
            return Err(anyhow!(
                "timed out waiting for Chrome DevTools WS endpoint (stderr: {})",
                stderr_tail.join(" | ")
            ));
        }
        tokio::select! {
            line = reader.next_line() => {
                match line {
                    Ok(Some(l)) => {
                        if let Some(pos) = l.find("ws://") {
                            return Ok(l[pos..].trim().to_string());
                        }
                        stderr_tail.push(l);
                        if stderr_tail.len() > 8 {
                            stderr_tail.remove(0);
                        }
                    }
                    _ => {
                        if active_port_path.exists() {
                            if let Ok(txt) = tokio::fs::read_to_string(&active_port_path).await {
                                let mut lines = txt.lines();
                                if let (Some(port), Some(path)) = (lines.next(), lines.next()) {
                                    let port = port.trim();
                                    let path = path.trim();
                                    if !port.is_empty() && path.starts_with('/') {
                                        return Ok(format!("ws://127.0.0.1:{port}{path}"));
                                    }
                                }
                            }
                        }
                        return Err(anyhow!(
                            "Chrome exited before opening DevTools WS (stderr: {})",
                            stderr_tail.join(" | ")
                        ));
                    }
                }
            }
            _ = tokio::time::sleep(Duration::from_millis(25)) => {
                if active_port_path.exists() {
                    if let Ok(txt) = tokio::fs::read_to_string(&active_port_path).await {
                        let mut lines = txt.lines();
                        if let (Some(port), Some(path)) = (lines.next(), lines.next()) {
                            let port = port.trim();
                            let path = path.trim();
                            if !port.is_empty() && path.starts_with('/') {
                                return Ok(format!("ws://127.0.0.1:{port}{path}"));
                            }
                        }
                    }
                }
            }
        }
    }
}

fn spawn_chrome(chrome_bin: &str, user_data_dir: &Path, opts: &ChromeLaunchOpts<'_>) -> Result<Child> {
    let mut cmd = Command::new(chrome_bin);
    cmd.arg(format!("--user-data-dir={}", user_data_dir.display()))
        .arg("--remote-debugging-port=0")
        .arg("--no-sandbox")
        .arg("--no-first-run")
        .arg("--no-default-browser-check")
        .arg("--disable-dev-shm-usage")
        .arg("--disable-gpu")
        .arg("--enable-unsafe-swiftshader")
        .arg("--disable-breakpad")
        .arg("--password-store=basic")
        .arg("--use-mock-keychain")
        .arg("--disable-popup-blocking")
        .arg("--metrics-recording-only")
        .arg("--disable-hang-monitor")
        .arg("--disable-features=Translate,BackForwardCache,AcceptCHFrame");

    if opts.lean_flags {
        cmd.arg("--in-process-gpu")
            .arg("--renderer-process-limit=1")
            .arg("--disable-crash-reporter")
            .arg("--noerrdialogs")
            .arg("--disable-background-networking")
            .arg("--disable-component-update")
            .arg("--disable-sync")
            .arg("--disable-extensions")
            .arg("--disable-default-apps")
            .arg("--disable-background-timer-throttling")
            .arg("--disable-renderer-backgrounding")
            .arg("--js-flags=--max-old-space-size=256");
    }

    if opts.headless {
        cmd.arg("--headless=new");
    } else if std::env::var("DISPLAY").unwrap_or_default().is_empty() {
        // Safe fallback when invoked in headless environment with no X server
        cmd.arg("--headless=new");
    }

    if let Some(proxy_url) = opts.proxy_arg {
        cmd.arg(format!("--proxy-server={proxy_url}"))
            .arg("--proxy-bypass-list=<-loopback>");
    }

    cmd.arg("about:blank");
    cmd.stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .kill_on_drop(true);

    cmd.spawn()
        .with_context(|| format!("spawn chrome for task {}", opts.task_id))
}

async fn wait_for_ready_state(cdp: &CdpClient, session_id: &str, deadline: Instant) -> Result<()> {
    let mut delay_ms = 5u64;
    loop {
        if Instant::now() >= deadline {
            return Err(anyhow!("page readyState timeout"));
        }
        let val = cdp.eval_str(session_id, "document.readyState").await?;
        if matches!(val.as_str(), Some("interactive") | Some("complete")) {
            return Ok(());
        }
        tokio::time::sleep(Duration::from_millis(delay_ms)).await;
        delay_ms = (delay_ms * 2).min(40);
    }
}

async fn wait_for_selector(cdp: &CdpClient, session_id: &str, selector: &str, timeout_ms: u64) -> Result<()> {
    let deadline = Instant::now() + Duration::from_millis(timeout_ms.max(1000));
    let sel_json = serde_json::to_string(selector)?;
    let expr = format!("Boolean(document.querySelector({sel_json}))");
    let mut delay_ms = 5u64;
    loop {
        let found = cdp.eval_str(session_id, &expr).await?.as_bool().unwrap_or(false);
        if found {
            return Ok(());
        }
        if Instant::now() >= deadline {
            return Err(anyhow!("wait timeout for selector {selector}"));
        }
        tokio::time::sleep(Duration::from_millis(delay_ms)).await;
        delay_ms = (delay_ms * 2).min(40);
    }
}

pub async fn run_chrome_task(
    opts: ChromeLaunchOpts<'_>,
    start_url: &str,
    steps: &[TaskStep],
) -> Result<ChromeExecutionOutput> {
    let t_start = Instant::now();
    let chrome_bin = resolve_chrome_binary()?;
    let user_data_dir: PathBuf = std::env::temp_dir().join(format!(
        "fp-rust-{}-{}",
        opts.task_id,
        Uuid::new_v4().simple()
    ));
    tokio::fs::create_dir_all(&user_data_dir).await?;

    struct TempCleanup(PathBuf);
    impl Drop for TempCleanup {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.0);
        }
    }
    let _cleanup = TempCleanup(user_data_dir.clone());

    let mut child = spawn_chrome(&chrome_bin, &user_data_dir, &opts)?;
    let pid = child.id().unwrap_or(0) as i32;

    let mut launch_ms_captured = 0u64;
    let res: Result<HashMap<String, Value>> = async {
        let ws_url = read_ws_url_from_child(&mut child, &user_data_dir).await?;
        launch_ms_captured = t_start.elapsed().as_millis() as u64;

        let cdp = CdpClient::connect(&ws_url).await?;
        let targets = cdp.call(None, "Target.getTargets", json!({})).await?;
        let existing_page = targets
            .get("targetInfos")
            .and_then(|v| v.as_array())
            .and_then(|arr| {
                arr.iter().find(|t| {
                    t.get("type").and_then(|x| x.as_str()) == Some("page")
                })
            })
            .and_then(|t| t.get("targetId").and_then(|x| x.as_str()))
            .map(str::to_string);

        let target_id = match existing_page {
            Some(tid) => tid,
            None => {
                let created = cdp
                    .call(None, "Target.createTarget", json!({ "url": "about:blank" }))
                    .await?;
                created
                    .get("targetId")
                    .and_then(|v| v.as_str())
                    .ok_or_else(|| anyhow!("missing targetId"))?
                    .to_string()
            }
        };

        let attached = cdp
            .call(
                None,
                "Target.attachToTarget",
                json!({ "targetId": target_id, "flatten": true }),
            )
            .await?;
        let session_id = attached
            .get("sessionId")
            .and_then(|v| v.as_str())
            .ok_or_else(|| anyhow!("missing sessionId"))?
            .to_string();

        cdp.call(Some(&session_id), "Page.enable", json!({})).await?;
        cdp.call(Some(&session_id), "Runtime.enable", json!({})).await?;

        let deadline = Instant::now() + Duration::from_secs(opts.timeout_secs.max(30));
        if !start_url.is_empty() {
            cdp.call(Some(&session_id), "Page.navigate", json!({ "url": start_url }))
                .await?;
            wait_for_ready_state(&cdp, &session_id, deadline).await?;
        }

        let mut extracted = HashMap::new();
        for step in steps {
            match step.action.as_str() {
                "navigate" => {
                    let target_u = if step.value.is_empty() { start_url } else { &step.value };
                    cdp.call(Some(&session_id), "Page.navigate", json!({ "url": target_u }))
                        .await?;
                    wait_for_ready_state(&cdp, &session_id, deadline).await?;
                }
                "wait" => {
                    let to = if step.timeout > 0 { step.timeout as u64 } else { 15000 };
                    wait_for_selector(&cdp, &session_id, &step.selector, to).await?;
                }
                "wait_not_present" => {
                    let to = if step.timeout > 0 { step.timeout as u64 } else { 15000 };
                    let d = Instant::now() + Duration::from_millis(to);
                    let sel_json = serde_json::to_string(&step.selector)?;
                    let expr = format!("Boolean(document.querySelector({sel_json}))");
                    while cdp.eval_str(&session_id, &expr).await?.as_bool().unwrap_or(false) {
                        if Instant::now() >= d {
                            return Err(anyhow!("wait_not_present timeout on {}", step.selector));
                        }
                        tokio::time::sleep(Duration::from_millis(15)).await;
                    }
                }
                "extract" => {
                    let sel_json = serde_json::to_string(&step.selector)?;
                    let expr = format!(
                        "(() => {{ const el = document.querySelector({sel_json}); return el ? el.innerText.trim() : null; }})()"
                    );
                    let val = cdp.eval_str(&session_id, &expr).await?;
                    let key = if step.var_name.is_empty() {
                        step.selector.clone()
                    } else {
                        step.var_name.clone()
                    };
                    extracted.insert(key, val);
                }
                "get_title" => {
                    let val = cdp.eval_str(&session_id, "document.title").await?;
                    let key = if step.var_name.is_empty() { "title".to_string() } else { step.var_name.clone() };
                    extracted.insert(key, val);
                }
                "eval" => {
                    let val = cdp.eval_str(&session_id, &step.value).await?;
                    if !step.var_name.is_empty() {
                        extracted.insert(step.var_name.clone(), val);
                    }
                }
                "click" => {
                    let sel_json = serde_json::to_string(&step.selector)?;
                    let expr = format!(
                        "(() => {{ const el = document.querySelector({sel_json}); if (!el) throw new Error('missing selector'); el.click(); return true; }})()"
                    );
                    cdp.eval_str(&session_id, &expr).await?;
                }
                "type" | "human_typing" => {
                    let sel_json = serde_json::to_string(&step.selector)?;
                    let val_json = serde_json::to_string(&step.value)?;
                    let expr = format!(
                        "(() => {{ const el = document.querySelector({sel_json}); if (!el) throw new Error('missing selector'); el.focus(); el.value = {val_json}; el.dispatchEvent(new Event('input', {{bubbles:true}})); el.dispatchEvent(new Event('change', {{bubbles:true}})); return true; }})()"
                    );
                    cdp.eval_str(&session_id, &expr).await?;
                }
                "scroll" => {
                    let expr = format!("window.scrollBy(0, {})", if step.duration != 0 { step.duration } else { 400 });
                    cdp.eval_str(&session_id, &expr).await?;
                }
                "sleep" | "pause" => {
                    let ms = step.duration.max(step.timeout).max(50) as u64;
                    tokio::time::sleep(Duration::from_millis(ms)).await;
                }
                _ => {
                    // Graceful pass-through evaluate/wait for unrecognized optional hints
                }
            }
        }

        let _ = tokio::time::timeout(Duration::from_secs(2), cdp.call(None, "Browser.close", json!({}))).await;
        Ok(extracted)
    }
    .await;

    let launch_ms = if launch_ms_captured > 0 { launch_ms_captured } else { t_start.elapsed().as_millis() as u64 };
    if tokio::time::timeout(Duration::from_millis(1200), child.wait())
        .await
        .is_err()
    {
        let _ = child.kill().await;
        let _ = child.wait().await;
    }

    let extracted_data = res?;
    Ok(ChromeExecutionOutput {
        pid,
        launch_ms,
        extracted_data,
    })
}
