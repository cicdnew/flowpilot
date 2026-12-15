#include "chrome_cdp.h"

#include <arpa/inet.h>
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <openssl/evp.h>
#include <openssl/rand.h>
#include <poll.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/types.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

static long mono_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return ts.tv_sec * 1000L + ts.tv_nsec / 1000000L;
}

static void sleep_ms(long ms) {
    struct timespec req;
    req.tv_sec = ms / 1000;
    req.tv_nsec = (ms % 1000) * 1000000L;
    nanosleep(&req, NULL);
}

static void rm_rf(const char *path) {
    DIR *d = opendir(path);
    if (!d) {
        rmdir(path);
        return;
    }
    struct dirent *ent;
    while ((ent = readdir(d)) != NULL) {
        if (strcmp(ent->d_name, ".") == 0 || strcmp(ent->d_name, "..") == 0) continue;
        char sub[1024];
        snprintf(sub, sizeof(sub), "%s/%s", path, ent->d_name);
        struct stat st;
        if (lstat(sub, &st) == 0) {
            if (S_ISDIR(st.st_mode)) rm_rf(sub);
            else unlink(sub);
        }
    }
    closedir(d);
    rmdir(path);
}

static const char *find_chrome_bin(char *buf, size_t cap) {
    const char *env = getenv("FLOWPILOT_CHROME_BIN");
    if (env && env[0] && access(env, X_OK) == 0) {
        snprintf(buf, cap, "%s", env);
        return buf;
    }
    const char *cands[] = {
        "/opt/google/chrome/google-chrome",
        "/usr/bin/google-chrome",
        "/usr/bin/chromium",
        "/usr/bin/chromium-browser",
    };
    for (size_t i = 0; i < sizeof(cands) / sizeof(cands[0]); i++) {
        if (access(cands[i], X_OK) == 0) {
            snprintf(buf, cap, "%s", cands[i]);
            return buf;
        }
    }
    return NULL;
}

static int parse_ws_url(const char *ws_url, int *out_port, char *out_path, size_t pcap) {
    const char *prefix = "ws://127.0.0.1:";
    const char *p = strstr(ws_url, prefix);
    if (!p) {
        prefix = "ws://localhost:";
        p = strstr(ws_url, prefix);
    }
    if (!p) return -1;
    p += strlen(prefix);
    *out_port = atoi(p);
    const char *slash = strchr(p, '/');
    if (!slash) return -1;
    size_t i = 0;
    while (slash[i] && slash[i] != '\r' && slash[i] != '\n' && slash[i] != ' ' && i + 1 < pcap) {
        out_path[i] = slash[i];
        i++;
    }
    out_path[i] = '\0';
    return (*out_port > 0 && out_path[0] == '/') ? 0 : -1;
}

static int ws_connect_loopback(int port, const char *path) {
    int fd = socket(AF_INET, SOCK_STREAM, 0);
    if (fd < 0) return -1;
    int yes = 1;
    setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &yes, sizeof(yes));
    struct timeval tv = {10, 0};
    setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
    setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));

    struct sockaddr_in addr;
    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    addr.sin_port = htons((uint16_t)port);
    if (connect(fd, (struct sockaddr *)&addr, sizeof(addr)) != 0) {
        close(fd);
        return -1;
    }

    uint8_t nonce[16];
    RAND_bytes(nonce, sizeof(nonce));
    uint8_t b64[64];
    int bl = EVP_EncodeBlock(b64, nonce, 16);
    b64[bl] = '\0';

    char req[1024];
    int n = snprintf(req, sizeof(req),
                     "GET %s HTTP/1.1\r\n"
                     "Host: 127.0.0.1:%d\r\n"
                     "Upgrade: websocket\r\n"
                     "Connection: Upgrade\r\n"
                     "Sec-WebSocket-Key: %s\r\n"
                     "Sec-WebSocket-Version: 13\r\n\r\n",
                     path, port, (const char *)b64);
    if (send(fd, req, (size_t)n, 0) != n) {
        close(fd);
        return -1;
    }

    char resp[4096];
    size_t rlen = 0;
    while (rlen + 1 < sizeof(resp)) {
        ssize_t r = recv(fd, resp + rlen, sizeof(resp) - 1 - rlen, 0);
        if (r <= 0) {
            close(fd);
            return -1;
        }
        rlen += (size_t)r;
        resp[rlen] = '\0';
        if (strstr(resp, "\r\n\r\n") != NULL) break;
    }
    if (strstr(resp, "101") == NULL) {
        close(fd);
        return -1;
    }
    return fd;
}

static int ws_write_all(int fd, const uint8_t *buf, size_t len) {
    size_t sent = 0;
    while (sent < len) {
        ssize_t n = send(fd, buf + sent, len - sent, MSG_NOSIGNAL);
        if (n <= 0) return -1;
        sent += (size_t)n;
    }
    return 0;
}

static int ws_read_exact(int fd, uint8_t *buf, size_t len) {
    size_t got = 0;
    while (got < len) {
        ssize_t n = recv(fd, buf + got, len - got, 0);
        if (n <= 0) return -1;
        got += (size_t)n;
    }
    return 0;
}

static int ws_send_text(int fd, const char *txt) {
    size_t len = strlen(txt);
    uint8_t mask[4];
    RAND_bytes(mask, 4);

    size_t hdr_len = 2;
    uint8_t hdr[14];
    hdr[0] = 0x81; /* FIN + Text */
    if (len <= 125) {
        hdr[1] = 0x80 | (uint8_t)len;
    } else if (len <= 65535) {
        hdr[1] = 0x80 | 126;
        hdr[2] = (uint8_t)((len >> 8) & 0xFF);
        hdr[3] = (uint8_t)(len & 0xFF);
        hdr_len = 4;
    } else {
        return -1;
    }
    memcpy(hdr + hdr_len, mask, 4);
    hdr_len += 4;

    uint8_t *frame = (uint8_t *)malloc(hdr_len + len);
    if (!frame) return -1;
    memcpy(frame, hdr, hdr_len);
    for (size_t i = 0; i < len; i++) {
        frame[hdr_len + i] = ((uint8_t)txt[i]) ^ mask[i % 4];
    }
    int rc = ws_write_all(fd, frame, hdr_len + len);
    free(frame);
    return rc;
}

/* Reads next complete text/close/ping frame from CDP websocket (handles PONG & fragmentation). */
static char *ws_recv_text(int fd, size_t *out_len) {
    char *acc = NULL;
    size_t acc_len = 0;

    for (;;) {
        uint8_t h[2];
        if (ws_read_exact(fd, h, 2) != 0) {
            free(acc);
            return NULL;
        }
        int fin = (h[0] & 0x80) != 0;
        int opcode = h[0] & 0x0F;
        int masked = (h[1] & 0x80) != 0;
        uint64_t plen = h[1] & 0x7F;
        if (plen == 126) {
            uint8_t ext[2];
            if (ws_read_exact(fd, ext, 2) != 0) { free(acc); return NULL; }
            plen = ((uint64_t)ext[0] << 8) | ext[1];
        } else if (plen == 127) {
            uint8_t ext[8];
            if (ws_read_exact(fd, ext, 8) != 0) { free(acc); return NULL; }
            plen = 0;
            for (int i = 0; i < 8; i++) plen = (plen << 8) | ext[i];
        }
        uint8_t mask[4] = {0};
        if (masked && ws_read_exact(fd, mask, 4) != 0) {
            free(acc);
            return NULL;
        }
        if (plen > 8 * 1024 * 1024) {
            free(acc);
            return NULL;
        }
        uint8_t *payload = (uint8_t *)malloc((size_t)plen + 1);
        if (!payload) { free(acc); return NULL; }
        if (plen > 0 && ws_read_exact(fd, payload, (size_t)plen) != 0) {
            free(payload);
            free(acc);
            return NULL;
        }
        if (masked) {
            for (size_t i = 0; i < plen; i++) payload[i] ^= mask[i % 4];
        }
        payload[plen] = '\0';

        if (opcode == 0x8) { /* Close */
            free(payload);
            free(acc);
            return NULL;
        }
        if (opcode == 0x9) { /* Ping -> Pong */
            uint8_t pong_hdr[6] = {0x8A, 0x80, 0, 0, 0, 0};
            ws_write_all(fd, pong_hdr, 6);
            free(payload);
            continue;
        }
        if (opcode == 0xA) { /* Pong */
            free(payload);
            continue;
        }
        if (opcode == 0x1 || opcode == 0x0) {
            char *next = (char *)realloc(acc, acc_len + (size_t)plen + 1);
            if (!next) {
                free(payload);
                free(acc);
                return NULL;
            }
            acc = next;
            memcpy(acc + acc_len, payload, (size_t)plen);
            acc_len += (size_t)plen;
            acc[acc_len] = '\0';
            free(payload);
            if (fin) {
                if (out_len) *out_len = acc_len;
                return acc;
            }
        } else {
            free(payload);
        }
    }
}

static char *cdp_call(int ws_fd, int *id_seq, const char *session_id, const char *method, const char *params_json) {
    int id = (*id_seq)++;
    char msg[4096];
    if (session_id && session_id[0]) {
        snprintf(msg, sizeof(msg),
                 "{\"id\":%d,\"sessionId\":\"%s\",\"method\":\"%s\",\"params\":%s}",
                 id, session_id, method, params_json ? params_json : "{}");
    } else {
        snprintf(msg, sizeof(msg),
                 "{\"id\":%d,\"method\":\"%s\",\"params\":%s}",
                 id, method, params_json ? params_json : "{}");
    }
    if (ws_send_text(ws_fd, msg) != 0) return NULL;

    char id_pat[32];
    snprintf(id_pat, sizeof(id_pat), "\"id\":%d", id);
    for (int tries = 0; tries < 256; tries++) {
        size_t rlen = 0;
        char *txt = ws_recv_text(ws_fd, &rlen);
        if (!txt) return NULL;
        if (strstr(txt, id_pat) != NULL) {
            return txt;
        }
        free(txt); /* skip CDP async events */
    }
    return NULL;
}

static int json_extract_str_after(const char *json, const char *key, char *out, size_t cap) {
    out[0] = '\0';
    char pat[128];
    snprintf(pat, sizeof(pat), "\"%s\":\"", key);
    const char *p = strstr(json, pat);
    if (!p) return -1;
    p += strlen(pat);
    size_t i = 0;
    while (*p && *p != '"' && i + 1 < cap) {
        if (*p == '\\' && *(p + 1)) p++;
        out[i++] = *p++;
    }
    out[i] = '\0';
    return 0;
}

static void js_sq_escape(const char *src, char *out, size_t cap) {
    size_t o = 0;
    out[o++] = '\'';
    for (const unsigned char *p = (const unsigned char *)src; *p && o + 8 < cap; p++) {
        if (*p == '\'' || *p == '\\') { out[o++] = '\\'; out[o++] = (char)*p; }
        else if (*p == '"') { out[o++] = '\\'; out[o++] = '"'; }
        else if (*p == '\n') { out[o++] = '\\'; out[o++] = 'n'; }
        else { out[o++] = (char)*p; }
    }
    out[o++] = '\'';
    out[o] = '\0';
}

static void json_escape(const char *src, char *out, size_t cap) {
    size_t o = 0;
    out[o++] = '"';
    for (const unsigned char *p = (const unsigned char *)src; *p && o + 8 < cap; p++) {
        if (*p == '"') { out[o++] = '\\'; out[o++] = '"'; }
        else if (*p == '\\') { out[o++] = '\\'; out[o++] = '\\'; }
        else if (*p == '\n') { out[o++] = '\\'; out[o++] = 'n'; }
        else { out[o++] = (char)*p; }
    }
    out[o++] = '"';
    out[o] = '\0';
}

int fp_chrome_run_cdp_task(const char *task_id,
                           const char *url,
                           const char *wait_selector,
                           const char *extract_selector,
                           const char *proxy_url,
                           int headless,
                           int lean_flags,
                           int timeout_sec,
                           FpChromeRunResult *out) {
    memset(out, 0, sizeof(*out));
    long t_start = mono_ms();

    char chrome_bin[512];
    if (!find_chrome_bin(chrome_bin, sizeof(chrome_bin))) {
        snprintf(out->error, sizeof(out->error), "Chrome executable not found");
        return -1;
    }

    char tmp_dir[512];
    uint8_t rnd[4];
    RAND_bytes(rnd, 4);
    snprintf(tmp_dir, sizeof(tmp_dir), "/tmp/fp-cobol-%s-%02x%02x%02x%02x",
             task_id ? task_id : "t", rnd[0], rnd[1], rnd[2], rnd[3]);
    mkdir(tmp_dir, 0700);

    int err_pipe[2];
    if (pipe(err_pipe) != 0) {
        rm_rf(tmp_dir);
        snprintf(out->error, sizeof(out->error), "pipe failed");
        return -1;
    }

    const char *disp = getenv("DISPLAY");
    int use_headless = headless || (!disp || !disp[0]);

    pid_t pid = fork();
    if (pid < 0) {
        close(err_pipe[0]);
        close(err_pipe[1]);
        rm_rf(tmp_dir);
        snprintf(out->error, sizeof(out->error), "fork failed");
        return -1;
    }

    if (pid == 0) {
        int devnull = open("/dev/null", O_RDWR);
        if (devnull >= 0) {
            dup2(devnull, STDIN_FILENO);
            dup2(devnull, STDOUT_FILENO);
            close(devnull);
        }
        dup2(err_pipe[1], STDERR_FILENO);
        close(err_pipe[0]);
        close(err_pipe[1]);

        char arg_udd[600], arg_proxy[320];
        snprintf(arg_udd, sizeof(arg_udd), "--user-data-dir=%s", tmp_dir);
        if (proxy_url && proxy_url[0]) {
            snprintf(arg_proxy, sizeof(arg_proxy), "--proxy-server=%s", proxy_url);
        }

        const char *argv[48];
        int argc = 0;
        argv[argc++] = chrome_bin;
        argv[argc++] = arg_udd;
        argv[argc++] = "--remote-debugging-port=0";
        argv[argc++] = "--no-sandbox";
        argv[argc++] = "--no-first-run";
        argv[argc++] = "--no-default-browser-check";
        argv[argc++] = "--disable-dev-shm-usage";
        argv[argc++] = "--disable-gpu";
        argv[argc++] = "--enable-unsafe-swiftshader";
        argv[argc++] = "--disable-breakpad";
        argv[argc++] = "--password-store=basic";
        argv[argc++] = "--use-mock-keychain";
        argv[argc++] = "--disable-popup-blocking";
        argv[argc++] = "--metrics-recording-only";
        argv[argc++] = "--disable-hang-monitor";
        argv[argc++] = "--disable-features=Translate,BackForwardCache,AcceptCHFrame";
        if (lean_flags) {
            argv[argc++] = "--in-process-gpu";
            argv[argc++] = "--renderer-process-limit=1";
            argv[argc++] = "--disable-crash-reporter";
            argv[argc++] = "--noerrdialogs";
            argv[argc++] = "--disable-background-networking";
            argv[argc++] = "--disable-component-update";
            argv[argc++] = "--disable-sync";
            argv[argc++] = "--disable-extensions";
            argv[argc++] = "--disable-default-apps";
            argv[argc++] = "--disable-background-timer-throttling";
            argv[argc++] = "--disable-renderer-backgrounding";
            argv[argc++] = "--js-flags=--max-old-space-size=256";
        }
        if (use_headless) {
            argv[argc++] = "--headless=new";
        }
        if (proxy_url && proxy_url[0]) {
            argv[argc++] = arg_proxy;
            argv[argc++] = "--proxy-bypass-list=<-loopback>";
        }
        argv[argc++] = "about:blank";
        argv[argc] = NULL;
        execvp(chrome_bin, (char *const *)argv);
        _exit(127);
    }

    close(err_pipe[1]);
    out->pid = (int)pid;

    /* Non-blocking wait on Chrome stderr for ws:// endpoint OR DevToolsActivePort */
    int flags = fcntl(err_pipe[0], F_GETFL, 0);
    fcntl(err_pipe[0], F_SETFL, flags | O_NONBLOCK);

    char ws_url[512] = {0};
    char errbuf[4096];
    size_t err_used = 0;
    long ws_deadline = mono_ms() + 45000L;
    char active_port_file[600];
    snprintf(active_port_file, sizeof(active_port_file), "%s/DevToolsActivePort", tmp_dir);

    while (mono_ms() < ws_deadline && !ws_url[0]) {
        struct pollfd pfd = {err_pipe[0], POLLIN, 0};
        poll(&pfd, 1, 20);
        if (pfd.revents & POLLIN) {
            if (err_used >= sizeof(errbuf) - 512) {
                size_t keep = 1024;
                memmove(errbuf, errbuf + err_used - keep, keep);
                err_used = keep;
                errbuf[err_used] = '\0';
            }
            ssize_t r = read(err_pipe[0], errbuf + err_used, sizeof(errbuf) - 1 - err_used);
            if (r > 0) {
                err_used += (size_t)r;
                errbuf[err_used] = '\0';
                const char *w = strstr(errbuf, "ws://");
                if (w) {
                    const char *nl = strpbrk(w, "\r\n");
                    if (nl) {
                        size_t wl = (size_t)(nl - w);
                        while (wl > 0 && w[wl - 1] == ' ') wl--;
                        if (wl >= sizeof(ws_url)) wl = sizeof(ws_url) - 1;
                        memcpy(ws_url, w, wl);
                        ws_url[wl] = '\0';
                        break;
                    }
                }
            }
        }
        FILE *af = fopen(active_port_file, "r");
        if (af) {
            char pstr[32] = {0}, ppath[256] = {0};
            if (fgets(pstr, sizeof(pstr), af) && fgets(ppath, sizeof(ppath), af)) {
                int pnum = atoi(pstr);
                char *nl = strpbrk(ppath, "\r\n");
                if (nl) *nl = '\0';
                if (pnum > 0 && ppath[0] == '/') {
                    snprintf(ws_url, sizeof(ws_url), "ws://127.0.0.1:%d%s", pnum, ppath);
                }
            }
            fclose(af);
        }
    }
    /* Keep stderr drained via /dev/null? No, avoid SIGPIPE in Chrome by keeping pipe until Browser.close */

    int dev_port = 0;
    char dev_path[256] = {0};
    int ws_fd = -1;
    if (getenv("FP_DEBUG")) fprintf(stderr, "[CDP] task=%s ws=%s url=%s proxy=%s\n", task_id, ws_url, url, proxy_url ? proxy_url : "none");
    if (!ws_url[0] || parse_ws_url(ws_url, &dev_port, dev_path, sizeof(dev_path)) != 0 ||
        (ws_fd = ws_connect_loopback(dev_port, dev_path)) < 0) {
        snprintf(out->error, sizeof(out->error), "failed to connect Chrome DevTools WS");
        close(err_pipe[0]);
        kill(pid, SIGKILL);
        waitpid(pid, NULL, 0);
        rm_rf(tmp_dir);
        return -1;
    }
    close(err_pipe[0]);
    out->launch_ms = mono_ms() - t_start;

    int seq = 1;
    char target_id[128] = {0};
    char session_id[128] = {0};

    char *targets = cdp_call(ws_fd, &seq, NULL, "Target.getTargets", "{}");
    if (targets) {
        /* Pick page target if present */
        const char *pt = strstr(targets, "\"type\":\"page\"");
        if (pt) {
            const char *scan = targets;
            while (scan < pt) {
                const char *found = strstr(scan, "\"targetId\":\"");
                if (!found || found > pt) break;
                json_extract_str_after(found, "targetId", target_id, sizeof(target_id));
                scan = found + 10;
            }
        }
        free(targets);
    }

    if (!target_id[0]) {
        char *cr = cdp_call(ws_fd, &seq, NULL, "Target.createTarget", "{\"url\":\"about:blank\"}");
        if (cr) {
            json_extract_str_after(cr, "targetId", target_id, sizeof(target_id));
            free(cr);
        }
    }

    if (target_id[0]) {
        char ap[256];
        snprintf(ap, sizeof(ap), "{\"targetId\":\"%s\",\"flatten\":true}", target_id);
        char *att = cdp_call(ws_fd, &seq, NULL, "Target.attachToTarget", ap);
        if (att) {
            json_extract_str_after(att, "sessionId", session_id, sizeof(session_id));
            free(att);
        }
    }

    if (!session_id[0]) {
        snprintf(out->error, sizeof(out->error), "Target.attachToTarget failed");
        close(ws_fd);
        kill(pid, SIGKILL);
        waitpid(pid, NULL, 0);
        rm_rf(tmp_dir);
        return -1;
    }

    free(cdp_call(ws_fd, &seq, session_id, "Page.enable", "{}"));
    free(cdp_call(ws_fd, &seq, session_id, "Runtime.enable", "{}"));

    char url_esc[1024];
    json_escape(url, url_esc, sizeof(url_esc));
    char nav_p[1100];
    snprintf(nav_p, sizeof(nav_p), "{\"url\":%s}", url_esc);
    free(cdp_call(ws_fd, &seq, session_id, "Page.navigate", nav_p));
    if (getenv("FP_DEBUG")) fprintf(stderr, "[CDP] navigated session=%s nav=%s\n", session_id, nav_p);

    long deadline = mono_ms() + (long)(timeout_sec > 0 ? timeout_sec : 60) * 1000L;
    int ready = 0;
    long delay = 5;
    while (mono_ms() < deadline) {
        char *r = cdp_call(ws_fd, &seq, session_id, "Runtime.evaluate",
                           "{\"expression\":\"location.href.startsWith('http') && (document.readyState==='interactive'||document.readyState==='complete')\",\"returnByValue\":true}");
        if (getenv("FP_DEBUG")) fprintf(stderr, "[CDP] ready_eval=%s\n", r ? r : "null");
        if (r && strstr(r, "\"value\":true")) {
            free(r);
            ready = 1;
            break;
        }
        free(r);
        sleep_ms(delay);
        if (delay < 40) delay *= 2;
    }

    if (getenv("FP_DEBUG")) {
        char *dbg = cdp_call(ws_fd, &seq, session_id, "Runtime.evaluate",
                             "{\"expression\":\"location.href + ' | ' + (document.body?document.body.innerHTML:'')\",\"returnByValue\":true}");
        fprintf(stderr, "[CDP] after_ready=%d dbg=%s\n", ready, dbg ? dbg : "null");
        free(dbg);
    }
    if (ready && wait_selector && wait_selector[0]) {
        char sel_esc[256];
        js_sq_escape(wait_selector, sel_esc, sizeof(sel_esc));
        char eval_p[512];
        snprintf(eval_p, sizeof(eval_p),
                 "{\"expression\":\"Boolean(document.querySelector(%s))\",\"returnByValue\":true}",
                 sel_esc);
        ready = 0;
        delay = 5;
        while (mono_ms() < deadline) {
            char *r = cdp_call(ws_fd, &seq, session_id, "Runtime.evaluate", eval_p);
            if (getenv("FP_DEBUG")) fprintf(stderr, "[CDP] wait_eval=%s\n", r ? r : "null");
            if (r && strstr(r, "\"value\":true")) {
                free(r);
                ready = 1;
                break;
            }
            free(r);
            sleep_ms(delay);
            if (delay < 40) delay *= 2;
        }
    }

    if (ready && extract_selector && extract_selector[0]) {
        char sel_esc[256];
        js_sq_escape(extract_selector, sel_esc, sizeof(sel_esc));
        char eval_p[640];
        snprintf(eval_p, sizeof(eval_p),
                 "{\"expression\":\"(() => { const el = document.querySelector(%s); return el ? el.innerText.trim() : ''; })()\",\"returnByValue\":true}",
                 sel_esc);
        char *r = cdp_call(ws_fd, &seq, session_id, "Runtime.evaluate", eval_p);
        if (getenv("FP_DEBUG")) fprintf(stderr, "[CDP] extract_eval=%s\n", r ? r : "null");
        if (r) {
            json_extract_str_after(r, "value", out->extracted, sizeof(out->extracted));
            free(r);
        }
    }

    free(cdp_call(ws_fd, &seq, NULL, "Browser.close", "{}"));
    if (getenv("FP_DEBUG")) fprintf(stderr, "[CDP] browser closed, extracted=%s\n", out->extracted);
    close(ws_fd);

    int waited = 0;
    for (int i = 0; i < 20; i++) {
        if (waitpid(pid, NULL, WNOHANG) == pid) {
            waited = 1;
            break;
        }
        sleep_ms(40);
    }
    if (!waited) {
        kill(pid, SIGKILL);
        waitpid(pid, NULL, 0);
    }
    rm_rf(tmp_dir);

    out->total_ms = mono_ms() - t_start;
    out->ok = (ready && out->extracted[0] != '\0') ? 1 : 0;
    if (!out->ok && !out->error[0]) {
        snprintf(out->error, sizeof(out->error), ready ? "empty extraction" : "timeout waiting page/selector");
    }
    return out->ok ? 0 : -1;
}
