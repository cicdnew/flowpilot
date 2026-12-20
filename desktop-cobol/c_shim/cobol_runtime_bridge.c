#include "cobol_runtime_bridge.h"
#include "chrome_cdp.h"
#include "gtk_ui.h"
#include "local_proxy.h"
#include "sqlite_crypto_shim.h"

#include <ctype.h>
#include <dirent.h>
#include <libcob.h>
#include <pthread.h>

static inline void cob_set_argc(int n) {
    cob_global *g = cob_get_global_ptr();
    if (g) g->cob_call_params = n;
}
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <time.h>
#include <unistd.h>

/* Fixed buffer widths matching COBOL COPYBOOK FLOWPILOT-TYPES.cpy */
#define W_ID 48
#define W_NAME 64
#define W_URL 256
#define W_SEL 64
#define W_SERVER 128
#define W_PROTO 16
#define W_CRED 64
#define W_GEO 16
#define W_STATUS 16
#define W_OUT 256

static FpDb *g_db = NULL;
static uint8_t g_key32[32];
static char g_data_dir[512] = {0};
static pthread_mutex_t g_cobol_mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_mutex_t g_db_mu = PTHREAD_MUTEX_INITIALIZER;

static int g_cfg_qconc = 200;
static int g_cfg_slots = 8;
static int g_cfg_proc_per_task = 1;
static int g_cfg_uniq_proxy = 1;
static int g_cfg_headless = 0;
static int g_cfg_lean = 1;
static int g_cfg_skip_seed = 1;

static int g_argc = 0;
static char **g_argv = NULL;

/* Captured GnuCOBOL CLI entrypoint saves argc/argv cleanly if invoked via main,
 * or parses /proc/self/cmdline on Linux cleanly so COBOL PROGRAM-ID can be main! */
static void load_proc_cmdline(char *buf, size_t cap, int *argc_out, char **argv_out, int max_args) {
    *argc_out = 0;
    FILE *f = fopen("/proc/self/cmdline", "rb");
    if (!f) return;
    size_t n = fread(buf, 1, cap - 1, f);
    fclose(f);
    buf[n] = '\0';
    size_t i = 0;
    while (i < n && *argc_out < max_args) {
        argv_out[(*argc_out)++] = buf + i;
        size_t slen = strlen(buf + i);
        i += slen + 1;
    }
}

static void cstr_to_cob(const char *src, char *dst, size_t cap) {
    memset(dst, ' ', cap);
    if (!src) return;
    size_t len = strlen(src);
    if (len > cap) len = cap;
    memcpy(dst, src, len);
}

static void cob_to_cstr(const char *src, size_t cap, char *dst, size_t dst_cap) {
    size_t len = cap;
    while (len > 0 && (src[len - 1] == ' ' || src[len - 1] == '\0')) {
        len--;
    }
    if (len >= dst_cap) len = dst_cap - 1;
    memcpy(dst, src, len);
    dst[len] = '\0';
}

long long fp_c_mono_ns(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (long long)ts.tv_sec * 1000000000LL + (long long)ts.tv_nsec;
}

static void now_iso(char *buf, size_t cap) {
    time_t t = time(NULL);
    struct tm tm;
    gmtime_r(&t, &tm);
    strftime(buf, cap, "%Y-%m-%dT%H:%M:%SZ", &tm);
}

static void mkdir_p(const char *dir) {
    char tmp[512];
    snprintf(tmp, sizeof(tmp), "%s", dir);
    for (char *p = tmp + 1; *p; p++) {
        if (*p == '/') {
            *p = '\0';
            mkdir(tmp, 0755);
            *p = '/';
        }
    }
    mkdir(tmp, 0755);
}

static int load_or_create_key(const char *data_dir, uint8_t key32[32]) {
    char kpath[600];
    snprintf(kpath, sizeof(kpath), "%s/.encryption_key", data_dir);
    FILE *f = fopen(kpath, "rb");
    if (f) {
        size_t n = fread(key32, 1, 32, f);
        fclose(f);
        if (n == 32) return 0;
    }
    FILE *ur = fopen("/dev/urandom", "rb");
    if (!ur || fread(key32, 1, 32, ur) != 32) {
        if (ur) fclose(ur);
        return -1;
    }
    fclose(ur);
    FILE *wf = fopen(kpath, "wb");
    if (!wf) return -1;
    fwrite(key32, 1, 32, wf);
    fclose(wf);
    chmod(kpath, 0600);
    return 0;
}

int fp_c_init_runtime(const char *data_dir_cob) {
    char dir[512];
    cob_to_cstr(data_dir_cob, 512, dir, sizeof(dir));
    if (!dir[0]) {
        const char *env = getenv("FLOWPILOT_DATA_DIR");
        if (env && env[0]) snprintf(dir, sizeof(dir), "%s", env);
        else {
            const char *home = getenv("HOME");
            snprintf(dir, sizeof(dir), "%s/.flowpilot", home ? home : "/tmp");
        }
    }
    snprintf(g_data_dir, sizeof(g_data_dir), "%s", dir);
    mkdir_p(g_data_dir);
    if (load_or_create_key(g_data_dir, g_key32) != 0) return -1;

    char db_path[600], err[256] = {0};
    snprintf(db_path, sizeof(db_path), "%s/tasks.db", g_data_dir);
    g_db = fp_db_open(db_path, err, sizeof(err));
    if (!g_db) {
        fprintf(stderr, "fp_db_open error: %s\n", err);
        return -1;
    }
    return 0;
}

void fp_c_shutdown_runtime(void) {
    if (g_db) {
        fp_db_close(g_db);
        g_db = NULL;
    }
}

/* Minimal JSON array of proxy objects parser for DB rows / bench_proxies.json */
static void extract_flat_str(const char *s, const char *e, const char *k, char *out, size_t cap) {
    out[0] = '\0';
    char pat[64];
    snprintf(pat, sizeof(pat), "\"%s\":", k);
    const char *p = strstr(s, pat);
    if (!p || p >= e) return;
    p += strlen(pat);
    while (p < e && (*p == ' ' || *p == '\t')) p++;
    if (p < e && *p == '"') {
        p++;
        size_t i = 0;
        while (p < e && *p != '"' && i + 1 < cap) {
            if (*p == '\\' && (p + 1) < e) p++;
            out[i++] = *p++;
        }
        out[i] = '\0';
    }
}

int fp_c_load_proxies_into_cobol(void) {
    if (!g_db) return -1;
    char err[256] = {0};
    char *json = fp_db_query_proxies_json(g_db, err, sizeof(err));
    if (!json) return -1;

    pthread_mutex_lock(&g_cobol_mu);
    cob_set_argc(0);
    FPPROXYCLEAR();
    const char *p = json;
    int count = 0;
    while ((p = strchr(p, '{')) != NULL) {
        const char *end = strchr(p + 1, '}');
        if (!end) break;
        char id[W_ID], srv[W_SERVER], proto[W_PROTO], u_enc[256], pw_enc[256], geo[W_GEO], st[W_STATUS];
        char u_dec[W_CRED] = {0}, pw_dec[W_CRED] = {0};
        extract_flat_str(p, end, "id", id, sizeof(id));
        extract_flat_str(p, end, "server", srv, sizeof(srv));
        extract_flat_str(p, end, "protocol", proto, sizeof(proto));
        extract_flat_str(p, end, "username", u_enc, sizeof(u_enc));
        extract_flat_str(p, end, "password", pw_enc, sizeof(pw_enc));
        extract_flat_str(p, end, "geo", geo, sizeof(geo));
        extract_flat_str(p, end, "status", st, sizeof(st));
        if (u_enc[0]) fp_aes_gcm_decrypt(g_key32, u_enc, u_dec, sizeof(u_dec));
        if (pw_enc[0]) fp_aes_gcm_decrypt(g_key32, pw_enc, pw_dec, sizeof(pw_dec));

        char cid[W_ID], csrv[W_SERVER], cproto[W_PROTO], cu[W_CRED], cpw[W_CRED], cgeo[W_GEO], cst[W_STATUS];
        cstr_to_cob(id, cid, W_ID);
        cstr_to_cob(srv, csrv, W_SERVER);
        cstr_to_cob(proto[0] ? proto : "http", cproto, W_PROTO);
        cstr_to_cob(u_dec, cu, W_CRED);
        cstr_to_cob(pw_dec, cpw, W_CRED);
        cstr_to_cob(geo, cgeo, W_GEO);
        cstr_to_cob(st, cst, W_STATUS);
        cob_set_argc(7);
        FPPROXYADD(cid, csrv, cproto, cu, cpw, cgeo, cst);
        count++;
        p = end + 1;
    }
    pthread_mutex_unlock(&g_cobol_mu);
    fp_free_string(json);
    return count;
}

int fp_c_import_proxies_json_file(const char *path_cob) {
    char path[512];
    cob_to_cstr(path_cob, 512, path, sizeof(path));
    if (!path[0]) return 0;

    FILE *f = fopen(path, "rb");
    if (!f) return -1;
    fseek(f, 0, SEEK_END);
    long sz = ftell(f);
    fseek(f, 0, SEEK_SET);
    if (sz <= 0 || sz > 4 * 1024 * 1024) {
        fclose(f);
        return -1;
    }
    char *buf = (char *)malloc((size_t)sz + 1);
    if (!buf) {
        fclose(f);
        return -1;
    }
    size_t nread = fread(buf, 1, (size_t)sz, f);
    buf[nread] = '\0';
    fclose(f);

    char now[32], err[256] = {0};
    now_iso(now, sizeof(now));
    pthread_mutex_lock(&g_db_mu);
    fp_db_begin(g_db, err, sizeof(err));
    const char *p = buf;
    int idx = 0;
    while ((p = strchr(p, '{')) != NULL) {
        const char *end = strchr(p + 1, '}');
        if (!end) break;
        char srv[W_SERVER], proto[W_PROTO], user[W_CRED], pass[W_CRED], geo[W_GEO];
        extract_flat_str(p, end, "server", srv, sizeof(srv));
        extract_flat_str(p, end, "protocol", proto, sizeof(proto));
        extract_flat_str(p, end, "username", user, sizeof(user));
        extract_flat_str(p, end, "password", pass, sizeof(pass));
        extract_flat_str(p, end, "geo", geo, sizeof(geo));
        char u_enc[256] = {0}, p_enc[256] = {0}, pid[48];
        snprintf(pid, sizeof(pid), "cobol-proxy-%d", idx++);
        if (user[0]) fp_aes_gcm_encrypt(g_key32, user, u_enc, sizeof(u_enc));
        if (pass[0]) fp_aes_gcm_encrypt(g_key32, pass, p_enc, sizeof(p_enc));
        fp_db_upsert_proxy(g_db, pid, srv, proto[0] ? proto : "http",
                           u_enc, p_enc, geo[0] ? geo : "US", "healthy",
                           1, 1.0, 0, 0, now, err, sizeof(err));
        p = end + 1;
    }
    fp_db_commit(g_db, err, sizeof(err));
    pthread_mutex_unlock(&g_db_mu);
    free(buf);
    return fp_c_load_proxies_into_cobol();
}

int fp_c_save_batch_to_sqlite(const char *bid_cob,
                              const char *bname_cob,
                              const int *task_count_p,
                              const char *url_base_cob,
                              const int *unique_proxy_p) {
    int task_count = task_count_p ? *task_count_p : 0;
    int unique_proxy = unique_proxy_p ? *unique_proxy_p : 1;
    char bid[W_ID], bname[W_NAME], url_base[W_URL], now[32], err[256] = {0};
    cob_to_cstr(bid_cob, W_ID, bid, sizeof(bid));
    cob_to_cstr(bname_cob, W_NAME, bname, sizeof(bname));
    cob_to_cstr(url_base_cob, W_URL, url_base, sizeof(url_base));
    now_iso(now, sizeof(now));

    pthread_mutex_lock(&g_db_mu);
    if (fp_db_begin(g_db, err, sizeof(err)) != 0) {
        pthread_mutex_unlock(&g_db_mu);
        return -1;
    }
    fp_db_insert_batch_group(g_db, bid, "", bname, task_count, now, err, sizeof(err));
    for (int i = 0; i < task_count; i++) {
        char tid[64], tname[64], turl[300];
        snprintf(tid, sizeof(tid), "cobol-t-%d", i);
        snprintf(tname, sizeof(tname), "%s-%d", bname, i);
        snprintf(turl, sizeof(turl), "%s%d", url_base, i);
        fp_db_insert_task(g_db, tid, tname, turl,
                          "[{\"action\":\"wait\",\"selector\":\"#out\"},{\"action\":\"extract\",\"selector\":\"#out\",\"varName\":\"out\"}]",
                          bid, "", "", "", "US", "", "strict",
                          unique_proxy, 1, 1, 5, "queued", 0, 90, "[]", now, err, sizeof(err));
    }
    fp_db_commit(g_db, err, sizeof(err));
    pthread_mutex_unlock(&g_db_mu);
    return 0;
}

typedef struct {
    int headless;
    int unique_mode;
    char geo[W_GEO];
} PoolCtx;

typedef struct {
    char task_id[W_ID];
    char status[16];
    int pid;
    char assigned_proxy[160];
    char extracted[W_OUT];
    char error[W_OUT];
    int launch_ms;
    int total_ms;
} OutcomeRec;

static OutcomeRec g_outcomes[2048];
static int g_outcome_count = 0;
static pthread_mutex_t g_out_mu = PTHREAD_MUTEX_INITIALIZER;

static void read_proc_tree_rss(pid_t root_pid, unsigned long *app_kb, unsigned long *chrome_kb, int *chrome_cnt) {
    *app_kb = 0;
    *chrome_kb = 0;
    *chrome_cnt = 0;

    typedef struct { pid_t pid; pid_t ppid; unsigned long rss; char comm[32]; } PE;
    static PE arr[2048];
    int n = 0;
    DIR *d = opendir("/proc");
    if (!d) return;
    struct dirent *ent;
    while ((ent = readdir(d)) != NULL && n < 2048) {
        if (!isdigit((unsigned char)ent->d_name[0])) continue;
        pid_t pid = (pid_t)atoi(ent->d_name);
        char sp[64], buf[512];
        snprintf(sp, sizeof(sp), "/proc/%d/stat", pid);
        FILE *f = fopen(sp, "r");
        if (!f) continue;
        size_t r = fread(buf, 1, sizeof(buf) - 1, f);
        fclose(f);
        if (r == 0) continue;
        buf[r] = '\0';
        char *lp = strchr(buf, '(');
        char *rp = strrchr(buf, ')');
        if (!lp || !rp || rp <= lp) continue;
        size_t clen = (size_t)(rp - lp - 1);
        if (clen >= sizeof(arr[n].comm)) clen = sizeof(arr[n].comm) - 1;
        memcpy(arr[n].comm, lp + 1, clen);
        arr[n].comm[clen] = '\0';
        char state = 0;
        pid_t ppid = 0;
        sscanf(rp + 2, "%c %d", &state, &ppid);
        arr[n].pid = pid;
        arr[n].ppid = ppid;
        arr[n].rss = 0;

        snprintf(sp, sizeof(sp), "/proc/%d/status", pid);
        FILE *sf = fopen(sp, "r");
        if (sf) {
            char line[256];
            while (fgets(line, sizeof(line), sf)) {
                if (strncmp(line, "VmRSS:", 6) == 0) {
                    sscanf(line + 6, "%lu", &arr[n].rss);
                    break;
                }
            }
            fclose(sf);
        }
        if (pid == root_pid) *app_kb = arr[n].rss;
        n++;
    }
    closedir(d);

    /* BFS descendants of root_pid */
    uint8_t mark[2048] = {0};
    for (int i = 0; i < n; i++) {
        if (arr[i].pid == root_pid) mark[i] = 1;
    }
    int changed = 1;
    while (changed) {
        changed = 0;
        for (int i = 0; i < n; i++) {
            if (mark[i]) continue;
            for (int j = 0; j < n; j++) {
                if (mark[j] && arr[i].ppid == arr[j].pid) {
                    mark[i] = 1;
                    changed = 1;
                    break;
                }
            }
        }
    }
    for (int i = 0; i < n; i++) {
        if (!mark[i] || arr[i].pid == root_pid) continue;
        if (strstr(arr[i].comm, "chrome") || strstr(arr[i].comm, "chromium")) {
            *chrome_kb += arr[i].rss;
            if (arr[i].ppid == root_pid) (*chrome_cnt)++;
        }
    }
}

typedef struct {
    int stop;
    unsigned long peak_app_kb;
    unsigned long peak_chrome_kb;
    unsigned long peak_total_kb;
} SamplerCtx;

static void *sampler_fn(void *arg) {
    SamplerCtx *s = (SamplerCtx *)arg;
    pid_t self = getpid();
    while (!__atomic_load_n(&s->stop, __ATOMIC_ACQUIRE)) {
        unsigned long a = 0, c = 0;
        int cnt = 0;
        read_proc_tree_rss(self, &a, &c, &cnt);
        unsigned long tot = a + c;
        if (a > s->peak_app_kb) s->peak_app_kb = a;
        if (c > s->peak_chrome_kb) s->peak_chrome_kb = c;
        if (tot > s->peak_total_kb) s->peak_total_kb = tot;
        struct timespec req = {0, 40000000L};
        nanosleep(&req, NULL);
    }
    return NULL;
}

static void *worker_thread_fn(void *arg) {
    PoolCtx *ctx = (PoolCtx *)arg;
    char cgeo[W_GEO];
    cstr_to_cob(ctx->geo, cgeo, W_GEO);

    for (;;) {
        int task_idx = 0, proxy_idx = 0;
        char c_tid[W_ID], c_url[W_URL], c_ws[W_SEL], c_es[W_SEL];
        char c_ps[W_SERVER], c_pp[W_PROTO], c_pu[W_CRED], c_pw[W_CRED];

        pthread_mutex_lock(&g_cobol_mu);
        cob_set_argc(12);
        int rc = FPQUEUEDEQUEUE(
            cgeo, &ctx->unique_mode,
            &task_idx, &proxy_idx,
            c_tid, c_url, c_ws, c_es,
            c_ps, c_pp, c_pu, c_pw);
        pthread_mutex_unlock(&g_cobol_mu);

        if (rc == -2) {
            struct timespec req = {0, 20000000L};
            nanosleep(&req, NULL);
            continue;
        }
        if (rc != 0) break;

        char tid[W_ID], url[W_URL], wsel[W_SEL], esel[W_SEL];
        char ps[W_SERVER], pp[W_PROTO], pu[W_CRED], pw[W_CRED];
        cob_to_cstr(c_tid, W_ID, tid, sizeof(tid));
        cob_to_cstr(c_url, W_URL, url, sizeof(url));
        cob_to_cstr(c_ws, W_SEL, wsel, sizeof(wsel));
        cob_to_cstr(c_es, W_SEL, esel, sizeof(esel));
        cob_to_cstr(c_ps, W_SERVER, ps, sizeof(ps));
        cob_to_cstr(c_pp, W_PROTO, pp, sizeof(pp));
        cob_to_cstr(c_pu, W_CRED, pu, sizeof(pu));
        cob_to_cstr(c_pw, W_CRED, pw, sizeof(pw));

        FpLocalTunnel *tun = NULL;
        char chrome_proxy[256] = {0};
        char assigned_label[256] = {0};
        if (ps[0]) {
            snprintf(assigned_label, sizeof(assigned_label), "%s://%s", pp[0] ? pp : "http", ps);
            if (pu[0] || pw[0] || strcasecmp(pp, "socks5") == 0) {
                int lport = 0;
                tun = fp_local_tunnel_start(ps, pp, pu, pw, &lport);
                if (tun && lport > 0) {
                    snprintf(chrome_proxy, sizeof(chrome_proxy), "http://127.0.0.1:%d", lport);
                } else {
                    snprintf(chrome_proxy, sizeof(chrome_proxy), "%s", assigned_label);
                }
            } else {
                snprintf(chrome_proxy, sizeof(chrome_proxy), "%s", assigned_label);
            }
        }

        FpChromeRunResult cres;
        fp_chrome_run_cdp_task(
            tid, url, wsel, esel,
            chrome_proxy[0] ? chrome_proxy : NULL,
            ctx->headless, g_cfg_lean, 90, &cres);

        if (tun) fp_local_tunnel_stop(tun);

        char c_ext[W_OUT], c_err[W_OUT];
        cstr_to_cob(cres.extracted, c_ext, W_OUT);
        cstr_to_cob(cres.error, c_err, W_OUT);

        int ok_flag = cres.ok ? 1 : 0;
        int lms = (int)cres.launch_ms;
        int tms = (int)cres.total_ms;
        pthread_mutex_lock(&g_cobol_mu);
        cob_set_argc(8);
        FPQUEUECOMPLETE(
            &task_idx, &proxy_idx,
            &ok_flag, &cres.pid,
            &lms, &tms,
            c_ext, c_err);
        pthread_mutex_unlock(&g_cobol_mu);

        char now[32], dberr[256] = {0};
        now_iso(now, sizeof(now));
        char rjson[640];
        snprintf(rjson, sizeof(rjson), "{\"extractedData\":{\"out\":\"%s\"}}", cres.extracted);
        pthread_mutex_lock(&g_db_mu);
        fp_db_update_task_running(g_db, tid, assigned_label, "US", cres.pid, now, dberr, sizeof(dberr));
        fp_db_update_task_terminal(g_db, tid, cres.ok ? "completed" : "failed", 0, cres.pid,
                                   cres.error, rjson, now, dberr, sizeof(dberr));
        pthread_mutex_unlock(&g_db_mu);

        pthread_mutex_lock(&g_out_mu);
        if (g_outcome_count < 2048) {
            OutcomeRec *rec = &g_outcomes[g_outcome_count++];
            snprintf(rec->task_id, sizeof(rec->task_id), "%s", tid);
            snprintf(rec->status, sizeof(rec->status), "%s", cres.ok ? "completed" : "failed");
            rec->pid = cres.pid;
            snprintf(rec->assigned_proxy, sizeof(rec->assigned_proxy), "%s", assigned_label);
            snprintf(rec->extracted, sizeof(rec->extracted), "%s", cres.extracted);
            snprintf(rec->error, sizeof(rec->error), "%s", cres.error);
            rec->launch_ms = (int)cres.launch_ms;
            rec->total_ms = (int)cres.total_ms;
        }
        pthread_mutex_unlock(&g_out_mu);
    }
    return NULL;
}

static int run_cobol_parallel_pool_impl(int task_count,
                                        int launch_slots,
                                        int use_unique_proxy,
                                        int headless,
                                        int json_output,
                                        const char *proxies_file) {
    (void)proxies_file;
    if (launch_slots < 1) launch_slots = 1;
    if (launch_slots > task_count && task_count > 0) launch_slots = task_count;
    if (launch_slots > 64) launch_slots = 64;
    g_outcome_count = 0;

    SamplerCtx sampler = {0, 0, 0, 0};
    pthread_t sth;
    pthread_create(&sth, NULL, sampler_fn, &sampler);

    struct rusage ru0, ru1;
    getrusage(RUSAGE_SELF, &ru0);
    long long t0 = fp_c_mono_ns();

    PoolCtx ctx;
    ctx.headless = headless;
    ctx.unique_mode = use_unique_proxy;
    snprintf(ctx.geo, sizeof(ctx.geo), "%s", "US");

    pthread_t workers[64];
    for (int i = 0; i < launch_slots; i++) {
        pthread_create(&workers[i], NULL, worker_thread_fn, &ctx);
    }
    for (int i = 0; i < launch_slots; i++) {
        pthread_join(workers[i], NULL);
    }

    long long t1 = fp_c_mono_ns();
    getrusage(RUSAGE_SELF, &ru1);
    __atomic_store_n(&sampler.stop, 1, __ATOMIC_RELEASE);
    pthread_join(sth, NULL);

    double wall_ms = (double)(t1 - t0) / 1e6;
    double cpu_user_ms = ((double)(ru1.ru_utime.tv_sec - ru0.ru_utime.tv_sec) * 1000.0 +
                          (double)(ru1.ru_utime.tv_usec - ru0.ru_utime.tv_usec) / 1000.0);
    double cpu_sys_ms = ((double)(ru1.ru_stime.tv_sec - ru0.ru_stime.tv_sec) * 1000.0 +
                         (double)(ru1.ru_stime.tv_usec - ru0.ru_stime.tv_usec) / 1000.0);

    int completed = 0, failed = 0, verified = 0;
    int pids[2048], npids = 0;
    char uniq_px[2048][160];
    int npx = 0;
    double launch_sum = 0;

    for (int i = 0; i < g_outcome_count; i++) {
        OutcomeRec *o = &g_outcomes[i];
        if (strcmp(o->status, "completed") == 0) {
            completed++;
            launch_sum += o->launch_ms;
        } else {
            failed++;
        }
        if (o->extracted[0]) verified++;
        if (o->pid > 0) {
            int seen = 0;
            for (int j = 0; j < npids; j++) if (pids[j] == o->pid) { seen = 1; break; }
            if (!seen) pids[npids++] = o->pid;
        }
        if (o->assigned_proxy[0]) {
            int seen = 0;
            for (int j = 0; j < npx; j++) if (strcmp(uniq_px[j], o->assigned_proxy) == 0) { seen = 1; break; }
            if (!seen) snprintf(uniq_px[npx++], 160, "%s", o->assigned_proxy);
        }
    }

    if (json_output) {
        printf("{\n");
        printf("  \"engine\": \"cobol-gnucobol3-gtk3\",\n");
        printf("  \"tasks_total\": %d,\n", task_count);
        printf("  \"tasks_completed\": %d,\n", completed);
        printf("  \"tasks_failed\": %d,\n", failed);
        printf("  \"distinct_pids\": %d,\n", npids);
        printf("  \"distinct_proxies\": %d,\n", npx);
        printf("  \"verified_extractions\": %d,\n", verified);
        printf("  \"total_wall_ms\": %.2f,\n", wall_ms);
        printf("  \"avg_launch_ms\": %.2f,\n", completed > 0 ? launch_sum / completed : 0.0);
        printf("  \"tasks_per_sec\": %.3f,\n", wall_ms > 0 ? (double)completed / (wall_ms / 1000.0) : 0.0);
        printf("  \"peak_app_rss_kb\": %lu,\n", sampler.peak_app_kb);
        printf("  \"peak_chrome_tree_rss_kb\": %lu,\n", sampler.peak_chrome_kb);
        printf("  \"peak_total_rss_kb\": %lu,\n", sampler.peak_total_kb);
        printf("  \"cpu_user_ms\": %.2f,\n", cpu_user_ms > 0 ? cpu_user_ms : 0.0);
        printf("  \"cpu_sys_ms\": %.2f,\n", cpu_sys_ms > 0 ? cpu_sys_ms : 0.0);
        printf("  \"outcomes\": [\n");
        for (int i = 0; i < g_outcome_count; i++) {
            OutcomeRec *o = &g_outcomes[i];
            printf("    {\"task_id\":\"%s\",\"status\":\"%s\",\"browser_pid\":%d,\"assigned_proxy\":\"%s\",\"extracted\":\"%s\",\"error\":\"%s\",\"launch_ms\":%d,\"total_ms\":%d}%s\n",
                   o->task_id, o->status, o->pid, o->assigned_proxy, o->extracted, o->error,
                   o->launch_ms, o->total_ms, (i + 1 < g_outcome_count) ? "," : "");
        }
        printf("  ]\n}\n");
    } else {
        printf("COBOL Bench: completed=%d/%d pids=%d proxies=%d wall_ms=%.1f peak_app_kb=%lu peak_chrome_kb=%lu\n",
               completed, task_count, npids, npx, wall_ms, sampler.peak_app_kb, sampler.peak_chrome_kb);
    }
    return failed > 0 ? 1 : 0;
}

int fp_c_run_cobol_parallel_pool(const int *task_count_p,
                                 const int *launch_slots_p,
                                 const int *use_unique_proxy_p,
                                 const int *headless_p,
                                 const int *json_output_p,
                                 const char *proxies_file) {
    return run_cobol_parallel_pool_impl(
        task_count_p ? *task_count_p : 0,
        launch_slots_p ? *launch_slots_p : 8,
        use_unique_proxy_p ? *use_unique_proxy_p : 1,
        headless_p ? *headless_p : 0,
        json_output_p ? *json_output_p : 0,
        proxies_file);
}

void fp_c_print_microbench_json(const int *tasks_p, const int *proxies_p, const double *db_ms_p, const double *cobol_lease_ms_p) {
    int tasks = tasks_p ? *tasks_p : 0;
    int proxies = proxies_p ? *proxies_p : 0;
    double db_ms = db_ms_p ? *db_ms_p : 0.0;
    double cobol_lease_ms = cobol_lease_ms_p ? *cobol_lease_ms_p : 0.0;
    unsigned long app_kb = 0, ch_kb = 0;
    int cnt = 0;
    read_proc_tree_rss(getpid(), &app_kb, &ch_kb, &cnt);
    printf("{\n");
    printf("  \"engine\": \"cobol-gnucobol3-libsqlite3\",\n");
    printf("  \"tasks\": %d,\n", tasks);
    printf("  \"proxies\": %d,\n", proxies);
    printf("  \"db_batch_insert_ms\": %.3f,\n", db_ms);
    printf("  \"cobol_queue_proxy_lease_ms\": %.3f,\n", cobol_lease_ms);
    printf("  \"leases_per_sec\": %.0f,\n", cobol_lease_ms > 0 ? (double)tasks / (cobol_lease_ms / 1000.0) : 0.0);
    printf("  \"rss_kb\": %lu\n", app_kb);
    printf("}\n");
}

/* GTK3 GUI callbacks backed cleanly by COBOL/SQLite runtime */
static char *gui_get_tasks(void *ud) {
    (void)ud;
    if (!g_db) return strdup("[]");
    char err[256] = {0};
    pthread_mutex_lock(&g_db_mu);
    char *s = fp_db_query_tasks_json(g_db, 200, err, sizeof(err));
    pthread_mutex_unlock(&g_db_mu);
    return s ? s : strdup("[]");
}

static char *gui_get_proxies(void *ud) {
    (void)ud;
    if (!g_db) return strdup("[]");
    char err[256] = {0};
    pthread_mutex_lock(&g_db_mu);
    char *s = fp_db_query_proxies_json(g_db, err, sizeof(err));
    pthread_mutex_unlock(&g_db_mu);
    if (!s) return strdup("[]");
    /* Redact raw username/password before UI display */
    size_t len = strlen(s) + 512;
    char *out = (char *)malloc(len);
    if (!out) return s;
    strcpy(out, "[");
    const char *p = s;
    int first = 1;
    while ((p = strchr(p, '{')) != NULL) {
        const char *e = strchr(p + 1, '}');
        if (!e) break;
        char id[64], srv[128], proto[24], u[256], pw[256], geo[24], st[24];
        extract_flat_str(p, e, "id", id, sizeof(id));
        extract_flat_str(p, e, "server", srv, sizeof(srv));
        extract_flat_str(p, e, "protocol", proto, sizeof(proto));
        extract_flat_str(p, e, "username", u, sizeof(u));
        extract_flat_str(p, e, "password", pw, sizeof(pw));
        extract_flat_str(p, e, "geo", geo, sizeof(geo));
        extract_flat_str(p, e, "status", st, sizeof(st));
        if (!first) strcat(out, ",");
        first = 0;
        char row[512];
        snprintf(row, sizeof(row),
                 "{\"id\":\"%s\",\"server\":\"%s\",\"protocol\":\"%s\",\"auth_masked\":\"%s\",\"geo\":\"%s\",\"status\":\"%s\",\"total_used\":\"0\"}",
                 id, srv, proto, (u[0] || pw[0]) ? "***:***" : "none", geo, st);
        strcat(out, row);
        p = e + 1;
    }
    strcat(out, "]");
    fp_free_string(s);
    return out;
}

static char *gui_get_metrics(void *ud) {
    (void)ud;
    unsigned long app_kb = 0, ch_kb = 0;
    int ch_cnt = 0;
    read_proc_tree_rss(getpid(), &app_kb, &ch_kb, &ch_cnt);
    char *sum = NULL;
    if (g_db) {
        pthread_mutex_lock(&g_db_mu);
        sum = fp_db_summary_json(g_db);
        pthread_mutex_unlock(&g_db_mu);
    }
    char *out = (char *)malloc(512);
    if (!sum) {
        snprintf(out, 512, "{\"queued\":0,\"running\":0,\"completed\":0,\"failed\":0,\"chrome_rss_mb\":\"%.1f\",\"active_chrome\":%d}",
                 (double)ch_kb / 1024.0, ch_cnt);
    } else {
        size_t sl = strlen(sum);
        if (sl > 1 && sum[sl - 1] == '}') sum[sl - 1] = '\0';
        snprintf(out, 512, "%s,\"chrome_rss_mb\":\"%.1f\",\"active_chrome\":%d}",
                 sum, (double)ch_kb / 1024.0, ch_cnt);
        fp_free_string(sum);
    }
    return out;
}

static int gui_get_cfg(void *ud, FpGuiConfig *out) {
    (void)ud;
    out->queue_concurrency = g_cfg_qconc;
    out->chrome_launch_slots = g_cfg_slots;
    out->process_per_task = g_cfg_proc_per_task;
    out->unique_proxy_per_process = g_cfg_uniq_proxy;
    out->headless = g_cfg_headless;
    out->lean_flags = g_cfg_lean;
    out->skip_history_seed = g_cfg_skip_seed;
    return 0;
}

static int gui_save_cfg(void *ud, const FpGuiConfig *c) {
    (void)ud;
    g_cfg_qconc = c->queue_concurrency;
    g_cfg_slots = c->chrome_launch_slots;
    g_cfg_proc_per_task = c->process_per_task;
    g_cfg_uniq_proxy = c->unique_proxy_per_process;
    g_cfg_headless = c->headless;
    g_cfg_lean = c->lean_flags;
    g_cfg_skip_seed = c->skip_history_seed;
    return 0;
}

typedef struct {
    int count;
    int slots;
    int uniq;
    int headless;
    char url_base[256];
    char name[64];
} GuiBatchBg;

static void *gui_batch_bg_fn(void *arg) {
    GuiBatchBg *b = (GuiBatchBg *)arg;
    fp_c_load_proxies_into_cobol();
    pthread_mutex_lock(&g_cobol_mu);
    cob_set_argc(0);
    FPQUEUERESET();
    int pri5 = 5;
    for (int i = 0; i < b->count; i++) {
        char c_id[W_ID], c_name[W_NAME], c_url[W_URL], c_ws[W_SEL], c_es[W_SEL];
        char tid[W_ID], tname[W_NAME], turl[W_URL];
        snprintf(tid, sizeof(tid), "gui-cob-%d-%ld", i, (long)time(NULL));
        snprintf(tname, sizeof(tname), "%s-%d", b->name, i);
        snprintf(turl, sizeof(turl), "%s%d", b->url_base, i);
        cstr_to_cob(tid, c_id, W_ID);
        cstr_to_cob(tname, c_name, W_NAME);
        cstr_to_cob(turl, c_url, W_URL);
        cstr_to_cob("body", c_ws, W_SEL);
        cstr_to_cob("body", c_es, W_SEL);
        cob_set_argc(6);
        FPQUEUEENQUEUE(c_id, c_name, c_url, c_ws, c_es, &pri5);
    }
    pthread_mutex_unlock(&g_cobol_mu);
    run_cobol_parallel_pool_impl(b->count, b->slots, b->uniq, b->headless, 0, NULL);
    free(b);
    return NULL;
}

static int gui_launch_batch(void *ud, const char *name, int count, const char *url_base,
                            int unique_proxy, int isolated, int launch_slots, int headless,
                            char *err_buf, size_t err_cap) {
    (void)ud; (void)isolated; (void)err_buf; (void)err_cap;
    GuiBatchBg *b = (GuiBatchBg *)calloc(1, sizeof(GuiBatchBg));
    if (!b) return -1;
    b->count = count;
    b->slots = launch_slots;
    b->uniq = unique_proxy;
    b->headless = headless;
    snprintf(b->url_base, sizeof(b->url_base), "%s", url_base ? url_base : "http://127.0.0.1:8080/task-");
    snprintf(b->name, sizeof(b->name), "%s", name ? name : "cobol-gui-batch");
    pthread_t th;
    if (pthread_create(&th, NULL, gui_batch_bg_fn, b) == 0) {
        pthread_detach(th);
        return 0;
    }
    free(b);
    return -1;
}

static int gui_bulk_add_proxies(void *ud, const char *lines, char *err_buf, size_t err_cap) {
    (void)ud;
    if (!g_db || !lines) return -1;
    char now[32];
    now_iso(now, sizeof(now));
    pthread_mutex_lock(&g_db_mu);
    fp_db_begin(g_db, err_buf, err_cap);
    const char *p = lines;
    int idx = 0;
    while (*p) {
        const char *nl = strchr(p, '\n');
        size_t len = nl ? (size_t)(nl - p) : strlen(p);
        char line[512];
        if (len >= sizeof(line)) len = sizeof(line) - 1;
        memcpy(line, p, len);
        line[len] = '\0';
        while (len > 0 && (line[len - 1] == '\r' || line[len - 1] == ' ')) line[--len] = '\0';
        if (line[0]) {
            char proto[16] = "http", srv[128] = {0}, user[64] = {0}, pass[64] = {0};
            const char *rest = line;
            const char *sep = strstr(line, "://");
            if (sep) {
                size_t pl = (size_t)(sep - line);
                if (pl < sizeof(proto)) { memcpy(proto, line, pl); proto[pl] = '\0'; }
                rest = sep + 3;
            }
            const char *at = strchr(rest, '@');
            if (at) {
                char cred[160];
                size_t cl = (size_t)(at - rest);
                if (cl >= sizeof(cred)) cl = sizeof(cred) - 1;
                memcpy(cred, rest, cl); cred[cl] = '\0';
                char *col = strchr(cred, ':');
                if (col) {
                    *col = '\0';
                    snprintf(user, sizeof(user), "%s", cred);
                    snprintf(pass, sizeof(pass), "%s", col + 1);
                } else {
                    snprintf(user, sizeof(user), "%s", cred);
                }
                snprintf(srv, sizeof(srv), "%s", at + 1);
            } else {
                snprintf(srv, sizeof(srv), "%s", rest);
            }
            char u_enc[256] = {0}, p_enc[256] = {0}, pid[64];
            snprintf(pid, sizeof(pid), "gui-px-%ld-%d", (long)time(NULL), idx++);
            if (user[0]) fp_aes_gcm_encrypt(g_key32, user, u_enc, sizeof(u_enc));
            if (pass[0]) fp_aes_gcm_encrypt(g_key32, pass, p_enc, sizeof(p_enc));
            fp_db_upsert_proxy(g_db, pid, srv, proto, u_enc, p_enc, "US", "healthy", 1, 1.0, 0, 0, now, err_buf, err_cap);
        }
        if (!nl) break;
        p = nl + 1;
    }
    fp_db_commit(g_db, err_buf, err_cap);
    pthread_mutex_unlock(&g_db_mu);
    fp_c_load_proxies_into_cobol();
    return 0;
}

static int gui_check_proxies(void *ud, char *err_buf, size_t err_cap) {
    (void)ud; (void)err_buf; (void)err_cap;
    fp_c_load_proxies_into_cobol();
    return 0;
}

static int gui_clear_tasks(void *ud) {
    (void)ud;
    if (!g_db) return -1;
    pthread_mutex_lock(&g_db_mu);
    int rc = fp_db_clear_tasks(g_db);
    pthread_mutex_unlock(&g_db_mu);
    return rc;
}

static char *gui_run_microbench(void *ud, int count) {
    (void)ud;
    long long t0 = fp_c_mono_ns();
    pthread_mutex_lock(&g_cobol_mu);
    cob_set_argc(0);
    FPPROXYCLEAR();
    for (int i = 0; i < 50; i++) {
        char pid[W_ID], srv[W_SERVER], pr[W_PROTO], u[W_CRED], pw[W_CRED], geo[W_GEO], st[W_STATUS];
        char pbuf[32], sbuf[64];
        snprintf(pbuf, sizeof(pbuf), "ub-%d", i);
        snprintf(sbuf, sizeof(sbuf), "127.0.0.1:%d", 20000 + i);
        cstr_to_cob(pbuf, pid, W_ID);
        cstr_to_cob(sbuf, srv, W_SERVER);
        cstr_to_cob("http", pr, W_PROTO);
        cstr_to_cob("u", u, W_CRED);
        cstr_to_cob("p", pw, W_CRED);
        cstr_to_cob("US", geo, W_GEO);
        cstr_to_cob("healthy", st, W_STATUS);
        cob_set_argc(7);
        FPPROXYADD(pid, srv, pr, u, pw, geo, st);
    }
    cob_set_argc(0);
    FPQUEUERESET();
    for (int i = 0; i < count && i < 2048; i++) {
        char tid[W_ID], nm[W_NAME], url[W_URL], ws[W_SEL], es[W_SEL];
        char tb[32];
        int pri = (i % 3) * 5;
        snprintf(tb, sizeof(tb), "ub-t-%d", i);
        cstr_to_cob(tb, tid, W_ID);
        cstr_to_cob(tb, nm, W_NAME);
        cstr_to_cob("http://127.0.0.1/t", url, W_URL);
        cstr_to_cob("#out", ws, W_SEL);
        cstr_to_cob("#out", es, W_SEL);
        cob_set_argc(6);
        FPQUEUEENQUEUE(tid, nm, url, ws, es, &pri);
    }
    char cgeo[W_GEO], o_tid[W_ID], o_url[W_URL], o_ws[W_SEL], o_es[W_SEL], o_ps[W_SERVER], o_pp[W_PROTO], o_pu[W_CRED], o_pw[W_CRED];
    char c_ext[W_OUT], c_err[W_OUT];
    cstr_to_cob("US", cgeo, W_GEO);
    cstr_to_cob("ok", c_ext, W_OUT);
    cstr_to_cob("", c_err, W_OUT);
    int ti = 0, pi = 0, uniq = 1, ok = 1, pid = 100, dms = 1;
    for (;;) {
        cob_set_argc(12);
        if (FPQUEUEDEQUEUE(cgeo, &uniq, &ti, &pi, o_tid, o_url, o_ws, o_es, o_ps, o_pp, o_pu, o_pw) != 0) break;
        cob_set_argc(8);
        FPQUEUECOMPLETE(&ti, &pi, &ok, &pid, &dms, &dms, c_ext, c_err);
    }
    pthread_mutex_unlock(&g_cobol_mu);
    long long t1 = fp_c_mono_ns();
    double elapsed_ms = (double)(t1 - t0) / 1e6;
    char *out = (char *)malloc(256);
    snprintf(out, 256, "{\"engine\":\"cobol-gnucobol3\",\"tasks\":%d,\"cobol_queue_lease_ms\":%.3f}", count, elapsed_ms);
    return out;
}

int fp_c_run_cobol_gui(const int *hold_ms_p, const int *json_probe_p) {
    int hold_ms = hold_ms_p ? *hold_ms_p : 0;
    int json_probe = json_probe_p ? *json_probe_p : 0;
    FpGuiCallbacks cb = {
        .get_tasks_json = gui_get_tasks,
        .get_proxies_json = gui_get_proxies,
        .get_metrics_json = gui_get_metrics,
        .get_config = gui_get_cfg,
        .save_config = gui_save_cfg,
        .launch_batch = gui_launch_batch,
        .bulk_add_proxies = gui_bulk_add_proxies,
        .check_proxies_health = gui_check_proxies,
        .clear_tasks = gui_clear_tasks,
        .run_microbench = gui_run_microbench,
        .free_str = fp_free_string,
    };
    FpGtkProbeResult probe;
    int rc = fp_gtk_run_desktop("FlowPilot — COBOL Native Engine (GTK3 Zero-GC)",
                                g_data_dir, &cb, NULL, hold_ms, &probe);
    if (json_probe) {
        printf("{\n");
        printf("  \"engine\": \"cobol-gtk3-gui\",\n");
        printf("  \"ok\": %s,\n", probe.ok ? "true" : "false");
        printf("  \"x11_window_mapped\": %s,\n", probe.xid ? "true" : "false");
        printf("  \"xid\": \"0x%lx\",\n", probe.xid);
        printf("  \"startup_ms\": %.2f,\n", probe.startup_ms);
        printf("  \"idle_rss_kb\": %ld,\n", probe.rss_kb);
        printf("  \"idle_vm_kb\": %ld,\n", probe.vm_kb);
        printf("  \"threads\": %d,\n", probe.threads);
        printf("  \"error\": \"%s\"\n", probe.error);
        printf("}\n");
    }
    return (rc == 0 && (!json_probe || probe.ok)) ? 0 : 1;
}

int fp_c_get_cli_arg_info(char *out_data_dir,
                          char *out_mode,
                          int *out_tasks,
                          int *out_slots,
                          char *out_url_base,
                          char *out_proxies_file,
                          int *out_headless,
                          int *out_json,
                          int *out_hold_ms) {
    static char cmdbuf[8192];
    static char *argv[128];
    int argc = 0;
    load_proc_cmdline(cmdbuf, sizeof(cmdbuf), &argc, argv, 128);
    (void)g_argc;
    (void)g_argv;

    char ddir[512] = "";
    char mode[32] = "gui";
    char url_base[256] = "http://127.0.0.1:8080/task-";
    char pfile[512] = "";
    int tasks = 10, slots = 8, headless = 0, json = 0, hold_ms = 2000;

    for (int i = 1; i < argc; i++) {
        const char *a = argv[i];
        if (strcmp(a, "--data-dir") == 0 && i + 1 < argc) {
            snprintf(ddir, sizeof(ddir), "%s", argv[++i]);
        } else if (strcmp(a, "--tasks") == 0 && i + 1 < argc) {
            tasks = atoi(argv[++i]);
        } else if (strcmp(a, "--launch-slots") == 0 && i + 1 < argc) {
            slots = atoi(argv[++i]);
        } else if (strcmp(a, "--url-base") == 0 && i + 1 < argc) {
            snprintf(url_base, sizeof(url_base), "%s", argv[++i]);
        } else if (strcmp(a, "--proxies-file") == 0 && i + 1 < argc) {
            snprintf(pfile, sizeof(pfile), "%s", argv[++i]);
        } else if (strcmp(a, "--hold-ms") == 0 && i + 1 < argc) {
            hold_ms = atoi(argv[++i]);
        } else if (strcmp(a, "--headless") == 0) {
            headless = 1;
        } else if (strcmp(a, "--json") == 0) {
            json = 1;
        } else if (strcmp(a, "bench") == 0 || strcmp(a, "microbench") == 0 ||
                   strcmp(a, "gui-probe") == 0 || strcmp(a, "test") == 0) {
            snprintf(mode, sizeof(mode), "%s", a);
        }
    }

    cstr_to_cob(ddir, out_data_dir, 512);
    cstr_to_cob(mode, out_mode, 32);
    *out_tasks = tasks;
    *out_slots = slots;
    cstr_to_cob(url_base, out_url_base, 256);
    cstr_to_cob(pfile, out_proxies_file, 512);
    *out_headless = headless;
    *out_json = json;
    *out_hold_ms = hold_ms;
    return 0;
}
