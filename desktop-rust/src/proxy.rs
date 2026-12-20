use crate::models::ProxyEntry;
use anyhow::{anyhow, Context, Result};
use base64::{engine::general_purpose::STANDARD as B64, Engine as _};
use std::collections::{HashMap, VecDeque};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::watch;
use tokio::task::JoinSet;

#[allow(dead_code)]
#[derive(Debug, Clone)]
pub struct ReservedProxy {
    pub entry: ProxyEntry,
    pub local_tunnel: Option<LocalTunnelHandle>,
}

#[allow(dead_code)]
impl ReservedProxy {
    pub fn chrome_proxy_arg(&self) -> String {
        if let Some(ref t) = self.local_tunnel {
            format!("http://127.0.0.1:{}", t.port)
        } else {
            let proto = if self.entry.protocol.is_empty() {
                "http"
            } else {
                self.entry.protocol.as_str()
            };
            format!("{proto}://{}", self.entry.server)
        }
    }
}

struct ProxySlot {
    entry: ProxyEntry,
    leased_to: Option<String>,
    recent_hits: VecDeque<Instant>,
}

struct TableInner {
    slots: Vec<ProxySlot>,
    id_to_idx: HashMap<String, usize>,
    task_to_idx: HashMap<String, usize>,
    cursor: usize,
}

#[derive(Clone)]
pub struct ProxyLeaseManager {
    inner: Arc<Mutex<TableInner>>,
}

impl ProxyLeaseManager {
    pub fn new(proxies: Vec<ProxyEntry>) -> Self {
        let mut id_to_idx = HashMap::with_capacity(proxies.len());
        let mut slots = Vec::with_capacity(proxies.len());
        for (i, p) in proxies.into_iter().enumerate() {
            id_to_idx.insert(p.id.clone(), i);
            slots.push(ProxySlot {
                entry: p,
                leased_to: None,
                recent_hits: VecDeque::new(),
            });
        }
        Self {
            inner: Arc::new(Mutex::new(TableInner {
                slots,
                id_to_idx,
                task_to_idx: HashMap::new(),
                cursor: 0,
            })),
        }
    }

    pub fn reload(&self, proxies: Vec<ProxyEntry>) {
        let mut guard = self.inner.lock().expect("proxy lease lock");
        let existing_leases: HashMap<String, String> = guard
            .slots
            .iter()
            .filter_map(|s| s.leased_to.as_ref().map(|tid| (s.entry.id.clone(), tid.clone())))
            .collect();

        let mut id_to_idx = HashMap::with_capacity(proxies.len());
        let mut task_to_idx = HashMap::new();
        let mut slots = Vec::with_capacity(proxies.len());
        for (i, p) in proxies.into_iter().enumerate() {
            let tid = existing_leases.get(&p.id).cloned();
            if let Some(ref t) = tid {
                task_to_idx.insert(t.clone(), i);
            }
            id_to_idx.insert(p.id.clone(), i);
            slots.push(ProxySlot {
                entry: p,
                leased_to: tid,
                recent_hits: VecDeque::new(),
            });
        }
        guard.slots = slots;
        guard.id_to_idx = id_to_idx;
        guard.task_to_idx = task_to_idx;
        if !guard.slots.is_empty() {
            guard.cursor %= guard.slots.len();
        } else {
            guard.cursor = 0;
        }
    }

    pub fn snapshot(&self) -> Vec<ProxyEntry> {
        let guard = self.inner.lock().expect("proxy lease lock");
        guard.slots.iter().map(|s| s.entry.clone()).collect()
    }

    /// Zero-DB-hit, zero-crypto-overhead in-memory reservation.
    pub fn reserve_for_task(
        &self,
        task_id: &str,
        geo: &str,
        fallback: &str,
        unique: bool,
    ) -> Result<Option<ProxyEntry>> {
        let mut guard = self.inner.lock().expect("proxy lease lock");
        if let Some(&idx) = guard.task_to_idx.get(task_id) {
            return Ok(Some(guard.slots[idx].entry.clone()));
        }
        let n = guard.slots.len();
        if n == 0 {
            if fallback == "direct" {
                return Ok(None);
            }
            return Err(anyhow!("no proxies registered in pool"));
        }

        let now = Instant::now();
        let start = guard.cursor % n;
        let geo_lower = geo.trim().to_ascii_lowercase();

        // Pass 1: match requested geo (or any if geo is empty)
        let mut chosen = Self::scan_slot(&mut guard.slots, start, unique, &geo_lower, false, now);
        // Pass 2: fallback to any healthy proxy if allowed
        if chosen.is_none() && !geo_lower.is_empty() && fallback == "any_healthy" {
            chosen = Self::scan_slot(&mut guard.slots, start, unique, &geo_lower, true, now);
        }

        match chosen {
            Some(idx) => {
                guard.cursor = (idx + 1) % n;
                let entry_clone = {
                    let slot = &mut guard.slots[idx];
                    slot.entry.total_used += 1;
                    slot.recent_hits.push_back(now);
                    if unique {
                        slot.leased_to = Some(task_id.to_string());
                    }
                    slot.entry.clone()
                };
                if unique {
                    guard.task_to_idx.insert(task_id.to_string(), idx);
                }
                Ok(Some(entry_clone))
            }
            None => {
                if fallback == "direct" {
                    Ok(None)
                } else {
                    Err(anyhow!("no unleased healthy proxy available (geo='{geo}', unique={unique})"))
                }
            }
        }
    }

    fn scan_slot(
        slots: &mut [ProxySlot],
        start: usize,
        unique: bool,
        geo_lower: &str,
        ignore_geo: bool,
        now: Instant,
    ) -> Option<usize> {
        let n = slots.len();
        let minute = Duration::from_secs(60);
        for offset in 0..n {
            let idx = (start + offset) % n;
            let s = &mut slots[idx];
            if s.entry.status != "healthy" {
                continue;
            }
            if unique && s.leased_to.is_some() {
                continue;
            }
            if !ignore_geo && !geo_lower.is_empty() && s.entry.geo.to_ascii_lowercase() != geo_lower {
                continue;
            }
            if s.entry.max_rpm > 0 {
                while let Some(&front) = s.recent_hits.front() {
                    if now.duration_since(front) >= minute {
                        s.recent_hits.pop_front();
                    } else {
                        break;
                    }
                }
                if s.recent_hits.len() >= s.entry.max_rpm as usize {
                    continue;
                }
            }
            return Some(idx);
        }
        None
    }

    pub fn release_for_task(&self, task_id: &str) {
        let mut guard = self.inner.lock().expect("proxy lease lock");
        if let Some(idx) = guard.task_to_idx.remove(task_id) {
            if let Some(slot) = guard.slots.get_mut(idx) {
                if slot.leased_to.as_deref() == Some(task_id) {
                    slot.leased_to = None;
                }
            }
        }
    }
}

#[derive(Debug, Clone)]
pub struct LocalTunnelHandle {
    pub port: u16,
    stop_tx: Arc<watch::Sender<bool>>,
}

impl LocalTunnelHandle {
    pub fn close(&self) {
        let _ = self.stop_tx.send(true);
    }
}

/// Starts a zero-auth loopback HTTP/CONNECT (or SOCKS5 bridge) tunnel so Chromium NEVER triggers
/// per-request CDP Fetch.enable auth interception.
pub async fn start_zero_auth_tunnel(entry: &ProxyEntry) -> Result<LocalTunnelHandle> {
    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .context("bind local loopback tunnel")?;
    let port = listener.local_addr()?.port();
    let (stop_tx, mut stop_rx) = watch::channel(false);

    let upstream_addr = strip_scheme(&entry.server);
    let upstream_proto = if entry.protocol.is_empty() {
        "http".to_string()
    } else {
        entry.protocol.to_ascii_lowercase()
    };
    let auth_header = if !entry.username.is_empty() || !entry.password.is_empty() {
        Some(B64.encode(format!("{}:{}", entry.username, entry.password)))
    } else {
        None
    };
    let socks_user = entry.username.clone();
    let socks_pass = entry.password.clone();

    tokio::spawn(async move {
        loop {
            tokio::select! {
                _ = stop_rx.changed() => {
                    if *stop_rx.borrow() {
                        break;
                    }
                }
                accepted = listener.accept() => {
                    let Ok((client, _)) = accepted else { break };
                    let addr = upstream_addr.clone();
                    let proto = upstream_proto.clone();
                    let auth = auth_header.clone();
                    let su = socks_user.clone();
                    let sp = socks_pass.clone();
                    tokio::spawn(async move {
                        let _ = relay_client(client, &addr, &proto, auth.as_deref(), &su, &sp).await;
                    });
                }
            }
        }
    });

    Ok(LocalTunnelHandle {
        port,
        stop_tx: Arc::new(stop_tx),
    })
}

fn strip_scheme(s: &str) -> String {
    s.split_once("://").map(|(_, rest)| rest).unwrap_or(s).to_string()
}

async fn relay_client(
    mut client: TcpStream,
    upstream_addr: &str,
    upstream_proto: &str,
    basic_b64: Option<&str>,
    socks_user: &str,
    socks_pass: &str,
) -> Result<()> {
    let mut buf = Vec::with_capacity(4096);
    let mut tmp = [0u8; 2048];
    let hdr_end = loop {
        let n = client.read(&mut tmp).await?;
        if n == 0 {
            return Ok(());
        }
        buf.extend_from_slice(&tmp[..n]);
        if let Some(pos) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
            break pos;
        }
        if buf.len() > 65536 {
            return Err(anyhow!("HTTP request header too large"));
        }
    };

    let head = std::str::from_utf8(&buf[..hdr_end]).context("invalid UTF-8 HTTP request")?;
    let mut lines = head.split("\r\n");
    let req_line = lines.next().unwrap_or("");
    let mut parts = req_line.split_whitespace();
    let method = parts.next().unwrap_or("");
    let target = parts.next().unwrap_or("");
    let version = parts.next().unwrap_or("HTTP/1.1");
    let remainder = &buf[hdr_end + 4..];

    if upstream_proto == "socks5" {
        return relay_via_socks5(
            client,
            upstream_addr,
            socks_user,
            socks_pass,
            method,
            target,
            version,
            head,
            remainder,
        )
        .await;
    }

    let mut upstream = TcpStream::connect(upstream_addr).await?;
    let _ = client.set_nodelay(true);
    let _ = upstream.set_nodelay(true);

    if method.eq_ignore_ascii_case("CONNECT") {
        let mut req = format!("{method} {target} {version}\r\nHost: {target}\r\n");
        if let Some(b64) = basic_b64 {
            req.push_str(&format!("Proxy-Authorization: Basic {b64}\r\n"));
        }
        req.push_str("\r\n");
        upstream.write_all(req.as_bytes()).await?;

        // Read upstream CONNECT status response
        let mut resp = Vec::with_capacity(1024);
        let resp_end = loop {
            let n = upstream.read(&mut tmp).await?;
            if n == 0 {
                return Err(anyhow!("upstream closed during CONNECT"));
            }
            resp.extend_from_slice(&tmp[..n]);
            if let Some(pos) = resp.windows(4).position(|w| w == b"\r\n\r\n") {
                break pos;
            }
            if resp.len() > 16384 {
                return Err(anyhow!("CONNECT response too large"));
            }
        };
        client.write_all(&resp[..resp_end + 4]).await?;
        if !remainder.is_empty() {
            upstream.write_all(remainder).await?;
        }
        if resp_end + 4 < resp.len() {
            client.write_all(&resp[resp_end + 4..]).await?;
        }
    } else {
        let mut rebuilt = String::with_capacity(buf.len() + 128);
        rebuilt.push_str(req_line);
        rebuilt.push_str("\r\n");
        for ln in head.split("\r\n").skip(1) {
            if !ln.to_ascii_lowercase().starts_with("proxy-authorization:") {
                rebuilt.push_str(ln);
                rebuilt.push_str("\r\n");
            }
        }
        if let Some(b64) = basic_b64 {
            rebuilt.push_str(&format!("Proxy-Authorization: Basic {b64}\r\n"));
        }
        rebuilt.push_str("\r\n");
        upstream.write_all(rebuilt.as_bytes()).await?;
        if !remainder.is_empty() {
            upstream.write_all(remainder).await?;
        }
    }

    let _ = tokio::io::copy_bidirectional(&mut client, &mut upstream).await;
    Ok(())
}

#[allow(clippy::too_many_arguments)]
async fn relay_via_socks5(
    mut client: TcpStream,
    socks_addr: &str,
    user: &str,
    pass: &str,
    method: &str,
    target: &str,
    version: &str,
    head: &str,
    remainder: &[u8],
) -> Result<()> {
    let (host, port) = if method.eq_ignore_ascii_case("CONNECT") {
        let (h, p) = target.rsplit_once(':').unwrap_or((target, "443"));
        (h.to_string(), p.parse::<u16>().unwrap_or(443))
    } else if let Some((_, after)) = target.split_once("://") {
        let hp = after.split('/').next().unwrap_or("");
        let (h, p) = hp.rsplit_once(':').unwrap_or((hp, "80"));
        (h.to_string(), p.parse::<u16>().unwrap_or(80))
    } else {
        ("127.0.0.1".to_string(), 80)
    };

    let mut upstream = TcpStream::connect(socks_addr).await?;
    let use_auth = !user.is_empty() || !pass.is_empty();
    if use_auth {
        upstream.write_all(&[0x05, 0x02, 0x00, 0x02]).await?;
    } else {
        upstream.write_all(&[0x05, 0x01, 0x00]).await?;
    }
    let mut greeting = [0u8; 2];
    upstream.read_exact(&mut greeting).await?;
    if greeting[0] != 0x05 {
        return Err(anyhow!("invalid SOCKS5 version"));
    }
    if greeting[1] == 0x02 {
        let ub = user.as_bytes();
        let pb = pass.as_bytes();
        let mut auth = Vec::with_capacity(3 + ub.len() + pb.len());
        auth.push(0x01);
        auth.push(ub.len().min(255) as u8);
        auth.extend_from_slice(&ub[..ub.len().min(255)]);
        auth.push(pb.len().min(255) as u8);
        auth.extend_from_slice(&pb[..pb.len().min(255)]);
        upstream.write_all(&auth).await?;
        let mut ar = [0u8; 2];
        upstream.read_exact(&mut ar).await?;
        if ar[1] != 0x00 {
            return Err(anyhow!("SOCKS5 auth failed"));
        }
    } else if greeting[1] != 0x00 {
        return Err(anyhow!("SOCKS5 auth method unsupported"));
    }

    let hb = host.as_bytes();
    let mut req = Vec::with_capacity(7 + hb.len());
    req.extend_from_slice(&[0x05, 0x01, 0x00, 0x03, hb.len().min(255) as u8]);
    req.extend_from_slice(&hb[..hb.len().min(255)]);
    req.extend_from_slice(&port.to_be_bytes());
    upstream.write_all(&req).await?;

    let mut rep = [0u8; 4];
    upstream.read_exact(&mut rep).await?;
    if rep[1] != 0x00 {
        return Err(anyhow!("SOCKS5 connect rejected: {}", rep[1]));
    }
    let addr_len = match rep[3] {
        0x01 => 4,
        0x04 => 16,
        0x03 => {
            let mut l = [0u8; 1];
            upstream.read_exact(&mut l).await?;
            l[0] as usize
        }
        _ => 0,
    };
    let mut skip = vec![0u8; addr_len + 2];
    upstream.read_exact(&mut skip).await?;

    if method.eq_ignore_ascii_case("CONNECT") {
        client
            .write_all(b"HTTP/1.1 200 Connection Established\r\n\r\n")
            .await?;
        if !remainder.is_empty() {
            upstream.write_all(remainder).await?;
        }
    } else {
        let path = target
            .split_once("://")
            .and_then(|(_, after)| after.split_once('/').map(|(_, p)| format!("/{p}")))
            .unwrap_or_else(|| target.to_string());
        let mut rebuilt = format!("{method} {path} {version}\r\n");
        for ln in head.split("\r\n").skip(1) {
            if !ln.to_ascii_lowercase().starts_with("proxy-") {
                rebuilt.push_str(ln);
                rebuilt.push_str("\r\n");
            }
        }
        rebuilt.push_str("\r\n");
        upstream.write_all(rebuilt.as_bytes()).await?;
        if !remainder.is_empty() {
            upstream.write_all(remainder).await?;
        }
    }

    let _ = tokio::io::copy_bidirectional(&mut client, &mut upstream).await;
    Ok(())
}

pub async fn check_proxies_health_parallel(proxies: Vec<ProxyEntry>) -> Vec<(String, String, i32)> {
    let mut set = JoinSet::new();
    for p in proxies {
        set.spawn(async move {
            let addr = strip_scheme(&p.server);
            let t0 = Instant::now();
            match tokio::time::timeout(Duration::from_secs(3), TcpStream::connect(&addr)).await {
                Ok(Ok(_stream)) => {
                    let ms = t0.elapsed().as_millis().max(1) as i32;
                    (p.id, "healthy".to_string(), ms)
                }
                _ => (p.id, "unhealthy".to_string(), 0),
            }
        });
    }
    let mut out = Vec::new();
    while let Some(res) = set.join_next().await {
        if let Ok(item) = res {
            out.push(item);
        }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    fn mk_proxy(id: &str, geo: &str) -> ProxyEntry {
        ProxyEntry {
            id: id.into(),
            server: format!("127.0.0.1:{}", 10000 + id.len()),
            protocol: "http".into(),
            username: "".into(),
            password: "".into(),
            geo: geo.into(),
            status: "healthy".into(),
            latency_ms: 1,
            success_rate: 1.0,
            total_used: 0,
            max_rpm: 0,
        }
    }

    #[test]
    fn unique_proxy_lease_prevents_duplicates() {
        let mgr = ProxyLeaseManager::new(vec![mk_proxy("p1", "US"), mk_proxy("p2", "US")]);
        let r1 = mgr.reserve_for_task("t1", "US", "strict", true).unwrap().unwrap();
        let r2 = mgr.reserve_for_task("t2", "US", "strict", true).unwrap().unwrap();
        assert_ne!(r1.id, r2.id);
        assert!(mgr.reserve_for_task("t3", "US", "strict", true).is_err());
        mgr.release_for_task("t1");
        let r3 = mgr.reserve_for_task("t3", "US", "strict", true).unwrap().unwrap();
        assert_eq!(r3.id, r1.id);
    }
}
