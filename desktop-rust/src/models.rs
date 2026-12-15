use serde::{Deserialize, Serialize};

#[allow(dead_code)]
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum TaskStatus {
    Pending,
    Queued,
    Running,
    Retrying,
    Completed,
    Failed,
    Cancelled,
}

#[allow(dead_code)]
impl TaskStatus {
    pub fn as_str(&self) -> &'static str {
        match self {
            TaskStatus::Pending => "pending",
            TaskStatus::Queued => "queued",
            TaskStatus::Running => "running",
            TaskStatus::Retrying => "retrying",
            TaskStatus::Completed => "completed",
            TaskStatus::Failed => "failed",
            TaskStatus::Cancelled => "cancelled",
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TaskStep {
    pub action: String,
    #[serde(default)]
    pub selector: String,
    #[serde(default)]
    pub value: String,
    #[serde(default)]
    pub timeout: i64,
    #[serde(default)]
    pub duration: i64,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub domain: String,
    #[serde(default)]
    pub path: String,
    #[serde(default)]
    pub var_name: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TaskProxySpec {
    #[serde(default)]
    pub server: String,
    #[serde(default)]
    pub protocol: String,
    #[serde(default)]
    pub username: String,
    #[serde(default)]
    pub password: String,
    #[serde(default)]
    pub geo: String,
    #[serde(default)]
    pub fallback: String,
    #[serde(default)]
    pub unique: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TaskSpec {
    pub id: String,
    pub name: String,
    pub url: String,
    pub steps: Vec<TaskStep>,
    pub batch_id: String,
    pub proxy: TaskProxySpec,
    pub isolated_browser: bool,
    pub skip_history_seed: bool,
    pub priority: i32,
    pub max_retries: i32,
    pub timeout_seconds: i32,
    pub tags: Vec<String>,
    pub created_at: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ProxyEntry {
    pub id: String,
    pub server: String,
    pub protocol: String,
    #[serde(skip_serializing)]
    pub username: String,
    #[serde(skip_serializing)]
    pub password: String,
    pub geo: String,
    pub status: String,
    pub latency_ms: i32,
    pub success_rate: f64,
    pub total_used: i32,
    pub max_rpm: i32,
}

impl ProxyEntry {
    pub fn endpoint(&self) -> String {
        let proto = if self.protocol.is_empty() {
            "http"
        } else {
            self.protocol.as_str()
        };
        if self.server.contains("://") {
            self.server.clone()
        } else {
            format!("{proto}://{}", self.server)
        }
    }

    pub fn masked_auth(&self) -> &'static str {
        if self.username.is_empty() && self.password.is_empty() {
            "none"
        } else {
            "***:***"
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RuntimeConfig {
    pub queue_concurrency: usize,
    pub chrome_launch_slots: usize,
    pub process_per_task: bool,
    pub unique_proxy_per_process: bool,
    pub headless: bool,
    pub lean_chrome_flags: bool,
    pub skip_history_seed: bool,
    pub step_timeout_ms: u64,
}

impl Default for RuntimeConfig {
    fn default() -> Self {
        Self {
            queue_concurrency: 200,
            chrome_launch_slots: 8,
            process_per_task: true,
            unique_proxy_per_process: true,
            headless: false,
            lean_chrome_flags: true,
            skip_history_seed: true,
            step_timeout_ms: 30_000,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TaskOutcome {
    pub task_id: String,
    pub status: String,
    pub browser_pid: i32,
    pub assigned_proxy: String,
    pub extracted: serde_json::Value,
    pub error: String,
    pub launch_ms: u64,
    pub total_ms: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct BenchReport {
    pub engine: String,
    pub tasks_total: usize,
    pub tasks_completed: usize,
    pub tasks_failed: usize,
    pub distinct_pids: usize,
    pub distinct_proxies: usize,
    pub verified_extractions: usize,
    pub total_wall_ms: f64,
    pub avg_launch_ms: f64,
    pub tasks_per_sec: f64,
    pub peak_app_rss_kb: u64,
    pub peak_chrome_tree_rss_kb: u64,
    pub peak_total_rss_kb: u64,
    pub cpu_user_ms: f64,
    pub cpu_sys_ms: f64,
    pub outcomes: Vec<TaskOutcome>,
}
