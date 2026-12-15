use std::collections::{HashMap, HashSet};
use std::fs;

#[allow(dead_code)]
#[derive(Debug, Clone, Default)]
pub struct ProcSnapshot {
    pub app_rss_kb: u64,
    pub app_vm_kb: u64,
    pub threads: u32,
    pub chrome_tree_rss_kb: u64,
    pub active_chrome_mains: u32,
}

pub fn read_self_rss_threads() -> (u64, u64, u32) {
    let mut rss_kb = 0u64;
    let mut vm_kb = 0u64;
    let mut threads = 1u32;
    if let Ok(content) = fs::read_to_string("/proc/self/status") {
        for line in content.lines() {
            if let Some(rest) = line.strip_prefix("VmRSS:") {
                if let Some(v) = rest.split_whitespace().next().and_then(|s| s.parse::<u64>().ok()) {
                    rss_kb = v;
                }
            } else if let Some(rest) = line.strip_prefix("VmSize:") {
                if let Some(v) = rest.split_whitespace().next().and_then(|s| s.parse::<u64>().ok()) {
                    vm_kb = v;
                }
            } else if let Some(rest) = line.strip_prefix("Threads:") {
                if let Some(v) = rest.split_whitespace().next().and_then(|s| s.parse::<u32>().ok()) {
                    threads = v;
                }
            }
        }
    }
    (rss_kb, vm_kb, threads)
}

pub fn read_process_tree_snapshot(root_pid: u32) -> ProcSnapshot {
    let (app_rss_kb, app_vm_kb, threads) = read_self_rss_threads();
    let mut info: HashMap<u32, (u32, String, u64)> = HashMap::new();
    let mut children: HashMap<u32, Vec<u32>> = HashMap::new();

    if let Ok(entries) = fs::read_dir("/proc") {
        for entry in entries.flatten() {
            let name = entry.file_name();
            let Some(name_str) = name.to_str() else { continue };
            let Ok(pid) = name_str.parse::<u32>() else { continue };

            let stat_path = format!("/proc/{pid}/stat");
            let status_path = format!("/proc/{pid}/status");
            let Ok(stat) = fs::read_to_string(&stat_path) else { continue };
            let Some(lparen) = stat.find('(') else { continue };
            let Some(rparen) = stat.rfind(')') else { continue };
            if rparen + 2 >= stat.len() {
                continue;
            }
            let comm = stat[lparen + 1..rparen].to_string();
            let mut after = stat[rparen + 2..].split_whitespace();
            let _state = after.next();
            let Some(ppid) = after.next().and_then(|s| s.parse::<u32>().ok()) else { continue };

            let mut rss_kb = 0u64;
            if let Ok(status) = fs::read_to_string(&status_path) {
                for line in status.lines() {
                    if let Some(rest) = line.strip_prefix("VmRSS:") {
                        if let Some(v) = rest.split_whitespace().next().and_then(|s| s.parse::<u64>().ok()) {
                            rss_kb = v;
                        }
                        break;
                    }
                }
            }
            children.entry(ppid).or_default().push(pid);
            info.insert(pid, (ppid, comm, rss_kb));
        }
    }

    let mut visited = HashSet::new();
    let mut stack = vec![root_pid];
    let mut chrome_tree_rss_kb = 0u64;
    let mut active_chrome_mains = 0u32;

    while let Some(cur) = stack.pop() {
        if !visited.insert(cur) {
            continue;
        }
        if let Some(ch_list) = children.get(&cur) {
            for &ch in ch_list {
                stack.push(ch);
            }
        }
        if cur != root_pid {
            if let Some((ppid, comm, rss)) = info.get(&cur) {
                let low = comm.to_ascii_lowercase();
                if low.contains("chrome") || low.contains("chromium") {
                    chrome_tree_rss_kb += *rss;
                    if *ppid == root_pid {
                        active_chrome_mains += 1;
                    }
                }
            }
        }
    }

    ProcSnapshot {
        app_rss_kb,
        app_vm_kb,
        threads,
        chrome_tree_rss_kb,
        active_chrome_mains,
    }
}

pub fn read_self_cpu_ms() -> (f64, f64) {
    let mut ru: libc::rusage = unsafe { std::mem::zeroed() };
    let rc = unsafe { libc::getrusage(libc::RUSAGE_SELF, &mut ru) };
    if rc != 0 {
        return (0.0, 0.0);
    }
    let user_ms = (ru.ru_utime.tv_sec as f64) * 1000.0 + (ru.ru_utime.tv_usec as f64) / 1000.0;
    let sys_ms = (ru.ru_stime.tv_sec as f64) * 1000.0 + (ru.ru_stime.tv_usec as f64) / 1000.0;
    (user_ms, sys_ms)
}
