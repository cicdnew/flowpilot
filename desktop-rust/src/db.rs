use crate::crypto::CryptoKey;
use crate::models::{ProxyEntry, TaskSpec};
use anyhow::{anyhow, Context, Result};
use serde::Deserialize;
use std::ffi::{CStr, CString};
use std::os::raw::{c_char, c_double, c_int};
use std::path::Path;
use std::sync::Mutex;

#[repr(C)]
struct FpDb {
    _private: [u8; 0],
}

extern "C" {
    fn fp_db_open(db_path: *const c_char, err_buf: *mut c_char, err_cap: usize) -> *mut FpDb;
    fn fp_db_close(db: *mut FpDb);
    fn fp_db_begin(db: *mut FpDb, err_buf: *mut c_char, err_cap: usize) -> c_int;
    fn fp_db_commit(db: *mut FpDb, err_buf: *mut c_char, err_cap: usize) -> c_int;
    fn fp_db_rollback(db: *mut FpDb) -> c_int;
    fn fp_db_insert_task(
        db: *mut FpDb,
        id: *const c_char,
        name: *const c_char,
        url: *const c_char,
        steps_json: *const c_char,
        batch_id: *const c_char,
        proxy_server: *const c_char,
        proxy_username_enc: *const c_char,
        proxy_password_enc: *const c_char,
        proxy_geo: *const c_char,
        proxy_protocol: *const c_char,
        proxy_fallback: *const c_char,
        proxy_unique: c_int,
        isolated_browser: c_int,
        skip_history_seed: c_int,
        priority: c_int,
        status: *const c_char,
        max_retries: c_int,
        timeout_seconds: c_int,
        tags_json: *const c_char,
        created_at: *const c_char,
        err_buf: *mut c_char,
        err_cap: usize,
    ) -> c_int;
    fn fp_db_update_task_running(
        db: *mut FpDb,
        id: *const c_char,
        assigned_proxy: *const c_char,
        assigned_proxy_geo: *const c_char,
        browser_pid: c_int,
        started_at: *const c_char,
        err_buf: *mut c_char,
        err_cap: usize,
    ) -> c_int;
    fn fp_db_update_task_terminal(
        db: *mut FpDb,
        id: *const c_char,
        status: *const c_char,
        retry_count: c_int,
        browser_pid: c_int,
        error_msg: *const c_char,
        result_json: *const c_char,
        completed_at: *const c_char,
        err_buf: *mut c_char,
        err_cap: usize,
    ) -> c_int;
    fn fp_db_insert_batch_group(
        db: *mut FpDb,
        id: *const c_char,
        flow_id: *const c_char,
        name: *const c_char,
        total: c_int,
        created_at: *const c_char,
        err_buf: *mut c_char,
        err_cap: usize,
    ) -> c_int;
    fn fp_db_upsert_proxy(
        db: *mut FpDb,
        id: *const c_char,
        server: *const c_char,
        protocol: *const c_char,
        username_enc: *const c_char,
        password_enc: *const c_char,
        geo: *const c_char,
        status: *const c_char,
        latency_ms: c_int,
        success_rate: c_double,
        total_used: c_int,
        max_rpm: c_int,
        created_at: *const c_char,
        err_buf: *mut c_char,
        err_cap: usize,
    ) -> c_int;
    fn fp_db_update_proxy_health(
        db: *mut FpDb,
        id: *const c_char,
        status: *const c_char,
        latency_ms: c_int,
        last_checked: *const c_char,
        err_buf: *mut c_char,
        err_cap: usize,
    ) -> c_int;
    fn fp_db_increment_proxy_used(db: *mut FpDb, id: *const c_char) -> c_int;
    fn fp_db_insert_task_event(
        db: *mut FpDb,
        id: *const c_char,
        task_id: *const c_char,
        batch_id: *const c_char,
        from_state: *const c_char,
        to_state: *const c_char,
        error_msg: *const c_char,
        timestamp: *const c_char,
    ) -> c_int;
    fn fp_db_query_proxies_json(db: *mut FpDb, err_buf: *mut c_char, err_cap: usize) -> *mut c_char;
    fn fp_db_query_tasks_json(
        db: *mut FpDb,
        limit: c_int,
        err_buf: *mut c_char,
        err_cap: usize,
    ) -> *mut c_char;
    fn fp_db_clear_tasks(db: *mut FpDb) -> c_int;
    fn fp_db_summary_json(db: *mut FpDb) -> *mut c_char;
    fn fp_free_string(s: *mut c_char);
}

struct DbPtr(*mut FpDb);
unsafe impl Send for DbPtr {}

pub struct Database {
    ptr: Mutex<DbPtr>,
    crypto: CryptoKey,
}

#[derive(Deserialize)]
struct RawProxyRow {
    id: String,
    server: String,
    protocol: String,
    username: String,
    password: String,
    geo: String,
    status: String,
    latency: i32,
    success_rate: f64,
    total_used: i32,
    max_requests_per_minute: i32,
}

fn cstr(s: &str) -> Result<CString> {
    CString::new(s).with_context(|| format!("string contains NUL byte"))
}

fn err_str(buf: &[u8]) -> String {
    let nul = buf.iter().position(|&b| b == 0).unwrap_or(buf.len());
    String::from_utf8_lossy(&buf[..nul]).to_string()
}

impl Drop for Database {
    fn drop(&mut self) {
        if let Ok(guard) = self.ptr.lock() {
            if !guard.0.is_null() {
                unsafe { fp_db_close(guard.0) };
            }
        }
    }
}

impl Database {
    pub fn open(data_dir: &Path) -> Result<Self> {
        let crypto = CryptoKey::load_or_create(data_dir)?;
        let db_path = data_dir.join("tasks.db");
        let c_path = cstr(&db_path.to_string_lossy())?;
        let mut err = [0u8; 512];
        let raw = unsafe { fp_db_open(c_path.as_ptr(), err.as_mut_ptr() as *mut c_char, err.len()) };
        if raw.is_null() {
            return Err(anyhow!("fp_db_open failed: {}", err_str(&err)));
        }
        Ok(Self {
            ptr: Mutex::new(DbPtr(raw)),
            crypto,
        })
    }

    pub fn insert_batch_tasks(
        &self,
        batch_id: &str,
        batch_name: &str,
        tasks: &[TaskSpec],
        created_at: &str,
    ) -> Result<()> {
        let guard = self.ptr.lock().map_err(|_| anyhow!("db mutex poisoned"))?;
        let db = guard.0;
        let mut err = [0u8; 512];

        unsafe {
            if fp_db_begin(db, err.as_mut_ptr() as *mut c_char, err.len()) != 0 {
                return Err(anyhow!("begin tx: {}", err_str(&err)));
            }
        }

        let res: Result<()> = (|| {
            let c_bid = cstr(batch_id)?;
            let c_flow = cstr("")?;
            let c_bname = cstr(batch_name)?;
            let c_ca = cstr(created_at)?;
            unsafe {
                if fp_db_insert_batch_group(
                    db,
                    c_bid.as_ptr(),
                    c_flow.as_ptr(),
                    c_bname.as_ptr(),
                    tasks.len() as c_int,
                    c_ca.as_ptr(),
                    err.as_mut_ptr() as *mut c_char,
                    err.len(),
                ) != 0
                {
                    return Err(anyhow!("insert batch_group: {}", err_str(&err)));
                }
            }

            let c_status = cstr("queued")?;
            for t in tasks {
                let steps_json = serde_json::to_string(&t.steps)?;
                let tags_json = serde_json::to_string(&t.tags)?;
                let enc_user = self.crypto.encrypt(&t.proxy.username)?;
                let enc_pass = self.crypto.encrypt(&t.proxy.password)?;

                let c_id = cstr(&t.id)?;
                let c_name = cstr(&t.name)?;
                let c_url = cstr(&t.url)?;
                let c_steps = cstr(&steps_json)?;
                let c_pserv = cstr(&t.proxy.server)?;
                let c_puser = cstr(&enc_user)?;
                let c_ppass = cstr(&enc_pass)?;
                let c_pgeo = cstr(&t.proxy.geo)?;
                let c_pproto = cstr(&t.proxy.protocol)?;
                let c_pfb = cstr(&t.proxy.fallback)?;
                let c_tags = cstr(&tags_json)?;
                let c_tca = cstr(&t.created_at)?;

                let rc = unsafe {
                    fp_db_insert_task(
                        db,
                        c_id.as_ptr(),
                        c_name.as_ptr(),
                        c_url.as_ptr(),
                        c_steps.as_ptr(),
                        c_bid.as_ptr(),
                        c_pserv.as_ptr(),
                        c_puser.as_ptr(),
                        c_ppass.as_ptr(),
                        c_pgeo.as_ptr(),
                        c_pproto.as_ptr(),
                        c_pfb.as_ptr(),
                        if t.proxy.unique { 1 } else { 0 },
                        if t.isolated_browser { 1 } else { 0 },
                        if t.skip_history_seed { 1 } else { 0 },
                        t.priority,
                        c_status.as_ptr(),
                        t.max_retries,
                        t.timeout_seconds,
                        c_tags.as_ptr(),
                        c_tca.as_ptr(),
                        err.as_mut_ptr() as *mut c_char,
                        err.len(),
                    )
                };
                if rc != 0 {
                    return Err(anyhow!("insert task {}: {}", t.id, err_str(&err)));
                }
            }
            Ok(())
        })();

        match res {
            Ok(()) => unsafe {
                if fp_db_commit(db, err.as_mut_ptr() as *mut c_char, err.len()) != 0 {
                    return Err(anyhow!("commit tx: {}", err_str(&err)));
                }
                Ok(())
            },
            Err(e) => {
                unsafe { fp_db_rollback(db) };
                Err(e)
            }
        }
    }

    pub fn update_task_running(
        &self,
        id: &str,
        assigned_proxy: &str,
        assigned_proxy_geo: &str,
        browser_pid: i32,
        started_at: &str,
    ) -> Result<()> {
        let guard = self.ptr.lock().map_err(|_| anyhow!("db mutex poisoned"))?;
        let mut err = [0u8; 512];
        let c_id = cstr(id)?;
        let c_ap = cstr(assigned_proxy)?;
        let c_geo = cstr(assigned_proxy_geo)?;
        let c_sa = cstr(started_at)?;
        let rc = unsafe {
            fp_db_update_task_running(
                guard.0,
                c_id.as_ptr(),
                c_ap.as_ptr(),
                c_geo.as_ptr(),
                browser_pid,
                c_sa.as_ptr(),
                err.as_mut_ptr() as *mut c_char,
                err.len(),
            )
        };
        if rc != 0 {
            return Err(anyhow!("update running: {}", err_str(&err)));
        }
        Ok(())
    }

    pub fn update_task_terminal(
        &self,
        id: &str,
        status: &str,
        retry_count: i32,
        browser_pid: i32,
        error_msg: &str,
        result_json: &str,
        completed_at: &str,
    ) -> Result<()> {
        let guard = self.ptr.lock().map_err(|_| anyhow!("db mutex poisoned"))?;
        let mut err = [0u8; 512];
        let c_id = cstr(id)?;
        let c_st = cstr(status)?;
        let c_err = cstr(error_msg)?;
        let c_res = cstr(result_json)?;
        let c_ca = cstr(completed_at)?;
        let rc = unsafe {
            fp_db_update_task_terminal(
                guard.0,
                c_id.as_ptr(),
                c_st.as_ptr(),
                retry_count,
                browser_pid,
                c_err.as_ptr(),
                c_res.as_ptr(),
                c_ca.as_ptr(),
                err.as_mut_ptr() as *mut c_char,
                err.len(),
            )
        };
        if rc != 0 {
            return Err(anyhow!("update terminal: {}", err_str(&err)));
        }
        Ok(())
    }

    pub fn upsert_proxies_batch(&self, proxies: &[ProxyEntry], created_at: &str) -> Result<()> {
        let guard = self.ptr.lock().map_err(|_| anyhow!("db mutex poisoned"))?;
        let db = guard.0;
        let mut err = [0u8; 512];
        unsafe {
            if fp_db_begin(db, err.as_mut_ptr() as *mut c_char, err.len()) != 0 {
                return Err(anyhow!("begin tx: {}", err_str(&err)));
            }
        }
        let res: Result<()> = (|| {
            let c_ca = cstr(created_at)?;
            for p in proxies {
                let enc_u = self.crypto.encrypt(&p.username)?;
                let enc_p = self.crypto.encrypt(&p.password)?;
                let c_id = cstr(&p.id)?;
                let c_srv = cstr(&p.server)?;
                let c_proto = cstr(&p.protocol)?;
                let c_u = cstr(&enc_u)?;
                let c_pw = cstr(&enc_p)?;
                let c_geo = cstr(&p.geo)?;
                let c_st = cstr(&p.status)?;
                let rc = unsafe {
                    fp_db_upsert_proxy(
                        db,
                        c_id.as_ptr(),
                        c_srv.as_ptr(),
                        c_proto.as_ptr(),
                        c_u.as_ptr(),
                        c_pw.as_ptr(),
                        c_geo.as_ptr(),
                        c_st.as_ptr(),
                        p.latency_ms,
                        p.success_rate,
                        p.total_used,
                        p.max_rpm,
                        c_ca.as_ptr(),
                        err.as_mut_ptr() as *mut c_char,
                        err.len(),
                    )
                };
                if rc != 0 {
                    return Err(anyhow!("upsert proxy {}: {}", p.id, err_str(&err)));
                }
            }
            Ok(())
        })();

        match res {
            Ok(()) => unsafe {
                if fp_db_commit(db, err.as_mut_ptr() as *mut c_char, err.len()) != 0 {
                    return Err(anyhow!("commit proxy tx: {}", err_str(&err)));
                }
                Ok(())
            },
            Err(e) => {
                unsafe { fp_db_rollback(db) };
                Err(e)
            }
        }
    }

    pub fn update_proxy_health(&self, id: &str, status: &str, latency_ms: i32, checked_at: &str) -> Result<()> {
        let guard = self.ptr.lock().map_err(|_| anyhow!("db mutex poisoned"))?;
        let mut err = [0u8; 512];
        let c_id = cstr(id)?;
        let c_st = cstr(status)?;
        let c_ck = cstr(checked_at)?;
        let rc = unsafe {
            fp_db_update_proxy_health(
                guard.0,
                c_id.as_ptr(),
                c_st.as_ptr(),
                latency_ms,
                c_ck.as_ptr(),
                err.as_mut_ptr() as *mut c_char,
                err.len(),
            )
        };
        if rc != 0 {
            return Err(anyhow!("update proxy health: {}", err_str(&err)));
        }
        Ok(())
    }

    pub fn increment_proxy_used(&self, id: &str) {
        if let Ok(guard) = self.ptr.lock() {
            if let Ok(c_id) = cstr(id) {
                unsafe { fp_db_increment_proxy_used(guard.0, c_id.as_ptr()) };
            }
        }
    }

    pub fn record_event(
        &self,
        id: &str,
        task_id: &str,
        batch_id: &str,
        from_state: &str,
        to_state: &str,
        error_msg: &str,
        timestamp: &str,
    ) {
        if let Ok(guard) = self.ptr.lock() {
            if let (Ok(ci), Ok(ct), Ok(cb), Ok(cf), Ok(cto), Ok(ce), Ok(cts)) = (
                cstr(id),
                cstr(task_id),
                cstr(batch_id),
                cstr(from_state),
                cstr(to_state),
                cstr(error_msg),
                cstr(timestamp),
            ) {
                unsafe {
                    fp_db_insert_task_event(
                        guard.0,
                        ci.as_ptr(),
                        ct.as_ptr(),
                        cb.as_ptr(),
                        cf.as_ptr(),
                        cto.as_ptr(),
                        ce.as_ptr(),
                        cts.as_ptr(),
                    );
                }
            }
        }
    }

    pub fn list_proxies_decrypted(&self) -> Result<Vec<ProxyEntry>> {
        let json_str = {
            let guard = self.ptr.lock().map_err(|_| anyhow!("db mutex poisoned"))?;
            let mut err = [0u8; 512];
            let raw = unsafe {
                fp_db_query_proxies_json(guard.0, err.as_mut_ptr() as *mut c_char, err.len())
            };
            if raw.is_null() {
                return Err(anyhow!("query proxies: {}", err_str(&err)));
            }
            let s = unsafe { CStr::from_ptr(raw) }.to_string_lossy().into_owned();
            unsafe { fp_free_string(raw) };
            s
        };
        let rows: Vec<RawProxyRow> = serde_json::from_str(&json_str)?;
        let mut out = Vec::with_capacity(rows.len());
        for r in rows {
            let username = self.crypto.decrypt(&r.username).unwrap_or_default();
            let password = self.crypto.decrypt(&r.password).unwrap_or_default();
            out.push(ProxyEntry {
                id: r.id,
                server: r.server,
                protocol: r.protocol,
                username,
                password,
                geo: r.geo,
                status: r.status,
                latency_ms: r.latency,
                success_rate: r.success_rate,
                total_used: r.total_used,
                max_rpm: r.max_requests_per_minute,
            });
        }
        Ok(out)
    }

    pub fn query_tasks_json(&self, limit: i32) -> Result<String> {
        let guard = self.ptr.lock().map_err(|_| anyhow!("db mutex poisoned"))?;
        let mut err = [0u8; 512];
        let raw = unsafe {
            fp_db_query_tasks_json(guard.0, limit, err.as_mut_ptr() as *mut c_char, err.len())
        };
        if raw.is_null() {
            return Err(anyhow!("query tasks: {}", err_str(&err)));
        }
        let s = unsafe { CStr::from_ptr(raw) }.to_string_lossy().into_owned();
        unsafe { fp_free_string(raw) };
        Ok(s)
    }

    pub fn summary_json(&self) -> Result<String> {
        let guard = self.ptr.lock().map_err(|_| anyhow!("db mutex poisoned"))?;
        let raw = unsafe { fp_db_summary_json(guard.0) };
        if raw.is_null() {
            return Ok("{\"total\":0}".to_string());
        }
        let s = unsafe { CStr::from_ptr(raw) }.to_string_lossy().into_owned();
        unsafe { fp_free_string(raw) };
        Ok(s)
    }

    pub fn clear_tasks(&self) -> Result<()> {
        let guard = self.ptr.lock().map_err(|_| anyhow!("db mutex poisoned"))?;
        let rc = unsafe { fp_db_clear_tasks(guard.0) };
        if rc != 0 {
            return Err(anyhow!("fp_db_clear_tasks failed"));
        }
        Ok(())
    }
}
