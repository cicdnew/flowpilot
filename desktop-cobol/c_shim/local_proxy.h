#ifndef FLOWPILOT_COBOL_LOCAL_PROXY_H
#define FLOWPILOT_COBOL_LOCAL_PROXY_H

#ifdef __cplusplus
extern "C" {
#endif

typedef struct FpLocalTunnel FpLocalTunnel;

/* Starts a zero-auth loopback TCP proxy forwarder bound on 127.0.0.1:<out_port>.
 * Upstream credentials are injected into HTTP/CONNECT or handled via SOCKS5 upstream
 * so Chrome never incurs CDP Fetch.enable auth pauses. Returns NULL on failure. */
FpLocalTunnel *fp_local_tunnel_start(const char *upstream_server,
                                     const char *protocol,
                                     const char *username,
                                     const char *password,
                                     int *out_port);

void fp_local_tunnel_stop(FpLocalTunnel *t);

#ifdef __cplusplus
}
#endif

#endif /* FLOWPILOT_COBOL_LOCAL_PROXY_H */
