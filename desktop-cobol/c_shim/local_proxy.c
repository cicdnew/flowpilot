#include "local_proxy.h"

#include <arpa/inet.h>
#include <errno.h>
#include <netdb.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <openssl/evp.h>
#include <poll.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>
#include <sys/socket.h>
#include <unistd.h>

struct FpLocalTunnel {
    int listen_fd;
    int wake_pipe[2];
    int port;
    atomic_int stop_flag;
    char upstream_host[300];
    char upstream_port[16];
    char protocol[16];
    char user[128];
    char pass[128];
    char basic_auth_hdr[512];
    pthread_t accept_thread;
};

typedef struct {
    FpLocalTunnel *tun;
    int client_fd;
} ConnArgs;

static void set_tcp_opts(int fd) {
    int yes = 1;
    setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &yes, sizeof(yes));
    struct timeval tv = {10, 0};
    setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
    setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));
}

static int connect_host_port(const char *host, const char *port) {
    struct addrinfo hints;
    memset(&hints, 0, sizeof(hints));
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_STREAM;
    struct addrinfo *res = NULL;
    if (getaddrinfo(host, port, &hints, &res) != 0) {
        return -1;
    }
    int fd = -1;
    for (struct addrinfo *p = res; p; p = p->ai_next) {
        fd = socket(p->ai_family, p->ai_socktype, p->ai_protocol);
        if (fd < 0) continue;
        if (connect(fd, p->ai_addr, p->ai_addrlen) == 0) {
            break;
        }
        close(fd);
        fd = -1;
    }
    freeaddrinfo(res);
    if (fd >= 0) set_tcp_opts(fd);
    return fd;
}

static int write_all(int fd, const void *buf, size_t len) {
    const uint8_t *p = (const uint8_t *)buf;
    size_t sent = 0;
    while (sent < len) {
        ssize_t n = send(fd, p + sent, len - sent, MSG_NOSIGNAL);
        if (n <= 0) {
            if (n < 0 && errno == EINTR) continue;
            return -1;
        }
        sent += (size_t)n;
    }
    return 0;
}

static void relay_bidirectional(int a, int b, atomic_int *stop_flag) {
    struct pollfd pfds[2];
    pfds[0].fd = a;
    pfds[0].events = POLLIN;
    pfds[1].fd = b;
    pfds[1].events = POLLIN;

    uint8_t buf[32768];
    while (!atomic_load(stop_flag)) {
        int rc = poll(pfds, 2, 250);
        if (rc < 0) {
            if (errno == EINTR) continue;
            break;
        }
        if (rc == 0) continue;
        for (int i = 0; i < 2; i++) {
            if (pfds[i].revents & POLLIN) {
                ssize_t n = recv(pfds[i].fd, buf, sizeof(buf), 0);
                if (n <= 0) return;
                int other = (i == 0) ? b : a;
                if (write_all(other, buf, (size_t)n) != 0) return;
            }
            if (pfds[i].revents & (POLLERR | POLLHUP | POLLNVAL)) {
                return;
            }
        }
    }
}

static const char *find_hdr_end(const char *buf, size_t len) {
    for (size_t i = 0; i + 3 < len; i++) {
        if (buf[i] == '\r' && buf[i + 1] == '\n' && buf[i + 2] == '\r' && buf[i + 3] == '\n') {
            return buf + i;
        }
    }
    return NULL;
}

static void parse_host_port_from_url(const char *target, char *host, size_t hcap, int *port, char *path, size_t pcap) {
    const char *after = strstr(target, "://");
    const char *hp = after ? after + 3 : target;
    const char *slash = strchr(hp, '/');
    size_t hplen = slash ? (size_t)(slash - hp) : strlen(hp);
    char hpbuf[256];
    if (hplen >= sizeof(hpbuf)) hplen = sizeof(hpbuf) - 1;
    memcpy(hpbuf, hp, hplen);
    hpbuf[hplen] = '\0';
    char *colon = strchr(hpbuf, ':');
    if (colon) {
        *colon = '\0';
        *port = atoi(colon + 1);
    } else {
        *port = 80;
    }
    snprintf(host, hcap, "%s", hpbuf);
    if (slash) {
        snprintf(path, pcap, "%s", slash);
    } else {
        snprintf(path, pcap, "/");
    }
}

static int handle_socks5_upstream(FpLocalTunnel *t,
                                  int client_fd,
                                  const char *method,
                                  const char *target,
                                  const char *version,
                                  const char *hdr,
                                  size_t hdr_len,
                                  const char *rest,
                                  size_t rest_len) {
    int up = connect_host_port(t->upstream_host, t->upstream_port);
    if (up < 0) return -1;

    char host[256] = {0};
    int port = 80;
    char path[1024] = "/";
    if (strcasecmp(method, "CONNECT") == 0) {
        char buf[300];
        snprintf(buf, sizeof(buf), "%s", target);
        char *c = strrchr(buf, ':');
        if (c) {
            *c = '\0';
            port = atoi(c + 1);
        } else {
            port = 443;
        }
        snprintf(host, sizeof(host), "%s", buf);
    } else {
        parse_host_port_from_url(target, host, sizeof(host), &port, path, sizeof(path));
    }

    int use_auth = (t->user[0] != '\0' || t->pass[0] != '\0');
    uint8_t greet[4] = {0x05, (uint8_t)(use_auth ? 2 : 1), 0x00, 0x02};
    if (write_all(up, greet, use_auth ? 4 : 3) != 0) {
        close(up);
        return -1;
    }
    uint8_t grsp[2] = {0};
    if (recv(up, grsp, 2, MSG_WAITALL) != 2 || grsp[0] != 0x05) {
        close(up);
        return -1;
    }
    if (grsp[1] == 0x02) {
        size_t ul = strlen(t->user), pl = strlen(t->pass);
        if (ul > 255) ul = 255;
        if (pl > 255) pl = 255;
        uint8_t auth[520];
        auth[0] = 0x01;
        auth[1] = (uint8_t)ul;
        memcpy(auth + 2, t->user, ul);
        auth[2 + ul] = (uint8_t)pl;
        memcpy(auth + 3 + ul, t->pass, pl);
        if (write_all(up, auth, 3 + ul + pl) != 0) {
            close(up);
            return -1;
        }
        uint8_t ar[2] = {0};
        if (recv(up, ar, 2, MSG_WAITALL) != 2 || ar[1] != 0x00) {
            close(up);
            return -1;
        }
    } else if (grsp[1] != 0x00) {
        close(up);
        return -1;
    }

    size_t hl = strlen(host);
    if (hl > 255) hl = 255;
    uint8_t req[270];
    req[0] = 0x05;
    req[1] = 0x01;
    req[2] = 0x00;
    req[3] = 0x03;
    req[4] = (uint8_t)hl;
    memcpy(req + 5, host, hl);
    req[5 + hl] = (uint8_t)((port >> 8) & 0xFF);
    req[6 + hl] = (uint8_t)(port & 0xFF);
    if (write_all(up, req, 7 + hl) != 0) {
        close(up);
        return -1;
    }

    uint8_t rep[4] = {0};
    if (recv(up, rep, 4, MSG_WAITALL) != 4 || rep[1] != 0x00) {
        close(up);
        return -1;
    }
    int skip = 0;
    if (rep[3] == 0x01) skip = 6;
    else if (rep[3] == 0x04) skip = 18;
    else if (rep[3] == 0x03) {
        uint8_t dl = 0;
        if (recv(up, &dl, 1, MSG_WAITALL) != 1) { close(up); return -1; }
        skip = dl + 2;
    }
    if (skip > 0) {
        uint8_t trash[260];
        if (recv(up, trash, (size_t)skip, MSG_WAITALL) != skip) { close(up); return -1; }
    }

    if (strcasecmp(method, "CONNECT") == 0) {
        const char *ok = "HTTP/1.1 200 Connection Established\r\n\r\n";
        write_all(client_fd, ok, strlen(ok));
        if (rest_len > 0) write_all(up, rest, rest_len);
    } else {
        char head_out[65536];
        int pos = snprintf(head_out, sizeof(head_out), "%s %s %s\r\n", method, path, version);
        const char *line = strstr(hdr, "\r\n");
        if (line) line += 2;
        const char *end = hdr + hdr_len;
        while (line && line < end && pos < (int)sizeof(head_out) - 256) {
            const char *next = strstr(line, "\r\n");
            size_t llen = next ? (size_t)(next - line) : (size_t)(end - line);
            if (llen > 0 && strncasecmp(line, "Proxy-", 6) != 0) {
                memcpy(head_out + pos, line, llen);
                pos += (int)llen;
                head_out[pos++] = '\r';
                head_out[pos++] = '\n';
            }
            if (!next) break;
            line = next + 2;
        }
        head_out[pos++] = '\r';
        head_out[pos++] = '\n';
        write_all(up, head_out, (size_t)pos);
        if (rest_len > 0) write_all(up, rest, rest_len);
    }

    relay_bidirectional(client_fd, up, &t->stop_flag);
    close(up);
    return 0;
}

static void *conn_worker(void *arg) {
    ConnArgs *ca = (ConnArgs *)arg;
    FpLocalTunnel *t = ca->tun;
    int cfd = ca->client_fd;
    free(ca);
    set_tcp_opts(cfd);

    char buf[65536];
    size_t len = 0;
    const char *hdr_end = NULL;
    while (len + 1 < sizeof(buf)) {
        ssize_t n = recv(cfd, buf + len, sizeof(buf) - 1 - len, 0);
        if (n <= 0) {
            close(cfd);
            return NULL;
        }
        len += (size_t)n;
        buf[len] = '\0';
        hdr_end = find_hdr_end(buf, len);
        if (hdr_end) break;
    }
    if (!hdr_end) {
        close(cfd);
        return NULL;
    }

    size_t hdr_len = (size_t)(hdr_end - buf);
    const char *rest = hdr_end + 4;
    size_t rest_len = len - hdr_len - 4;

    char method[32] = {0}, target[2048] = {0}, version[32] = "HTTP/1.1";
    const char *crlf = strstr(buf, "\r\n");
    if (!crlf) {
        close(cfd);
        return NULL;
    }
    char reqline[2200];
    size_t rl_len = (size_t)(crlf - buf);
    if (rl_len >= sizeof(reqline)) rl_len = sizeof(reqline) - 1;
    memcpy(reqline, buf, rl_len);
    reqline[rl_len] = '\0';
    sscanf(reqline, "%31s %2047s %31s", method, target, version);

    if (strcasecmp(t->protocol, "socks5") == 0) {
        handle_socks5_upstream(t, cfd, method, target, version, buf, hdr_len, rest, rest_len);
        close(cfd);
        return NULL;
    }

    int up = connect_host_port(t->upstream_host, t->upstream_port);
    if (up < 0) {
        close(cfd);
        return NULL;
    }

    if (strcasecmp(method, "CONNECT") == 0) {
        char out[4096];
        int n = snprintf(out, sizeof(out), "%s %s %s\r\nHost: %s\r\n%s\r\n",
                         method, target, version, target, t->basic_auth_hdr);
        if (write_all(up, out, (size_t)n) == 0) {
            char rbuf[8192];
            size_t rlen = 0;
            const char *rend = NULL;
            while (rlen + 1 < sizeof(rbuf)) {
                ssize_t rn = recv(up, rbuf + rlen, sizeof(rbuf) - 1 - rlen, 0);
                if (rn <= 0) break;
                rlen += (size_t)rn;
                rbuf[rlen] = '\0';
                rend = find_hdr_end(rbuf, rlen);
                if (rend) break;
            }
            if (rend) {
                size_t rhlen = (size_t)(rend - rbuf) + 4;
                write_all(cfd, rbuf, rhlen);
                if (rest_len > 0) write_all(up, rest, rest_len);
                if (rlen > rhlen) write_all(cfd, rbuf + rhlen, rlen - rhlen);
                relay_bidirectional(cfd, up, &t->stop_flag);
            }
        }
    } else {
        char out[65536];
        int pos = snprintf(out, sizeof(out), "%s\r\n", reqline);
        const char *line = crlf + 2;
        const char *end = buf + hdr_len;
        while (line < end && pos < (int)sizeof(out) - 600) {
            const char *next = strstr(line, "\r\n");
            size_t llen = next ? (size_t)(next - line) : (size_t)(end - line);
            if (llen > 0 && strncasecmp(line, "Proxy-Authorization:", 20) != 0) {
                memcpy(out + pos, line, llen);
                pos += (int)llen;
                out[pos++] = '\r';
                out[pos++] = '\n';
            }
            if (!next) break;
            line = next + 2;
        }
        if (t->basic_auth_hdr[0]) {
            pos += snprintf(out + pos, sizeof(out) - (size_t)pos, "%s", t->basic_auth_hdr);
        }
        pos += snprintf(out + pos, sizeof(out) - (size_t)pos, "\r\n");
        if (write_all(up, out, (size_t)pos) == 0) {
            if (rest_len > 0) write_all(up, rest, rest_len);
            relay_bidirectional(cfd, up, &t->stop_flag);
        }
    }

    close(up);
    close(cfd);
    return NULL;
}

static void *accept_loop(void *arg) {
    FpLocalTunnel *t = (FpLocalTunnel *)arg;
    struct pollfd pfds[2];
    pfds[0].fd = t->listen_fd;
    pfds[0].events = POLLIN;
    pfds[1].fd = t->wake_pipe[0];
    pfds[1].events = POLLIN;

    while (!atomic_load(&t->stop_flag)) {
        int rc = poll(pfds, 2, 250);
        if (rc < 0) {
            if (errno == EINTR) continue;
            break;
        }
        if (pfds[1].revents & POLLIN) break;
        if (pfds[0].revents & POLLIN) {
            int cfd = accept(t->listen_fd, NULL, NULL);
            if (cfd < 0) continue;
            ConnArgs *ca = (ConnArgs *)malloc(sizeof(ConnArgs));
            if (!ca) {
                close(cfd);
                continue;
            }
            ca->tun = t;
            ca->client_fd = cfd;
            pthread_t th;
            if (pthread_create(&th, NULL, conn_worker, ca) == 0) {
                pthread_detach(th);
            } else {
                free(ca);
                close(cfd);
            }
        }
    }
    return NULL;
}

FpLocalTunnel *fp_local_tunnel_start(const char *upstream_server,
                                     const char *protocol,
                                     const char *username,
                                     const char *password,
                                     int *out_port) {
    if (!upstream_server || !upstream_server[0]) return NULL;
    FpLocalTunnel *t = (FpLocalTunnel *)calloc(1, sizeof(FpLocalTunnel));
    if (!t) return NULL;
    t->listen_fd = -1;
    t->wake_pipe[0] = -1;
    t->wake_pipe[1] = -1;
    atomic_init(&t->stop_flag, 0);

    const char *hp = strstr(upstream_server, "://");
    hp = hp ? hp + 3 : upstream_server;
    char hpbuf[280];
    snprintf(hpbuf, sizeof(hpbuf), "%s", hp);
    char *colon = strrchr(hpbuf, ':');
    if (colon) {
        *colon = '\0';
        snprintf(t->upstream_host, sizeof(t->upstream_host), "%s", hpbuf);
        snprintf(t->upstream_port, sizeof(t->upstream_port), "%s", colon + 1);
    } else {
        snprintf(t->upstream_host, sizeof(t->upstream_host), "%s", hpbuf);
        snprintf(t->upstream_port, sizeof(t->upstream_port), "8080");
    }

    snprintf(t->protocol, sizeof(t->protocol), "%s", (protocol && protocol[0]) ? protocol : "http");
    snprintf(t->user, sizeof(t->user), "%s", username ? username : "");
    snprintf(t->pass, sizeof(t->pass), "%s", password ? password : "");

    if (t->user[0] || t->pass[0]) {
        char creds[300];
        int clen = snprintf(creds, sizeof(creds), "%s:%s", t->user, t->pass);
        uint8_t b64[450];
        int blen = EVP_EncodeBlock(b64, (const uint8_t *)creds, clen);
        b64[blen] = '\0';
        snprintf(t->basic_auth_hdr, sizeof(t->basic_auth_hdr), "Proxy-Authorization: Basic %s\r\n", (const char *)b64);
    }

    if (pipe(t->wake_pipe) != 0) {
        free(t);
        return NULL;
    }

    t->listen_fd = socket(AF_INET, SOCK_STREAM, 0);
    if (t->listen_fd < 0) {
        close(t->wake_pipe[0]);
        close(t->wake_pipe[1]);
        free(t);
        return NULL;
    }
    int yes = 1;
    setsockopt(t->listen_fd, SOL_SOCKET, SO_REUSEADDR, &yes, sizeof(yes));

    struct sockaddr_in addr;
    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    addr.sin_port = 0;

    if (bind(t->listen_fd, (struct sockaddr *)&addr, sizeof(addr)) != 0 ||
        listen(t->listen_fd, 64) != 0) {
        close(t->listen_fd);
        close(t->wake_pipe[0]);
        close(t->wake_pipe[1]);
        free(t);
        return NULL;
    }

    socklen_t alen = sizeof(addr);
    getsockname(t->listen_fd, (struct sockaddr *)&addr, &alen);
    t->port = ntohs(addr.sin_port);
    if (out_port) *out_port = t->port;

    if (pthread_create(&t->accept_thread, NULL, accept_loop, t) != 0) {
        close(t->listen_fd);
        close(t->wake_pipe[0]);
        close(t->wake_pipe[1]);
        free(t);
        return NULL;
    }
    return t;
}

void fp_local_tunnel_stop(FpLocalTunnel *t) {
    if (!t) return;
    atomic_store(&t->stop_flag, 1);
    if (t->wake_pipe[1] >= 0) {
        uint8_t b = 1;
        ssize_t unused = write(t->wake_pipe[1], &b, 1);
        (void)unused;
    }
    pthread_join(t->accept_thread, NULL);
    if (t->listen_fd >= 0) close(t->listen_fd);
    if (t->wake_pipe[0] >= 0) close(t->wake_pipe[0]);
    if (t->wake_pipe[1] >= 0) close(t->wake_pipe[1]);
    free(t);
}
