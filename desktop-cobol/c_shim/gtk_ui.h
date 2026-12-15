#ifndef FLOWPILOT_GTK_UI_H
#define FLOWPILOT_GTK_UI_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct {
    int queue_concurrency;
    int chrome_launch_slots;
    int process_per_task;
    int unique_proxy_per_process;
    int headless;
    int lean_flags;
    int skip_history_seed;
} FpGuiConfig;

typedef struct {
    char *(*get_tasks_json)(void *user_data);
    char *(*get_proxies_json)(void *user_data);
    char *(*get_metrics_json)(void *user_data);
    int (*get_config)(void *user_data, FpGuiConfig *out_cfg);
    int (*save_config)(void *user_data, const FpGuiConfig *cfg);
    int (*launch_batch)(void *user_data,
                        const char *name,
                        int count,
                        const char *url_base,
                        int unique_proxy,
                        int isolated,
                        int launch_slots,
                        int headless,
                        char *err_buf,
                        size_t err_cap);
    int (*bulk_add_proxies)(void *user_data, const char *lines, char *err_buf, size_t err_cap);
    int (*check_proxies_health)(void *user_data, char *err_buf, size_t err_cap);
    int (*clear_tasks)(void *user_data);
    char *(*run_microbench)(void *user_data, int count);
    void (*free_str)(char *s);
} FpGuiCallbacks;

typedef struct {
    int ok;
    unsigned long xid;
    long rss_kb;
    long vm_kb;
    int threads;
    double startup_ms;
    char error[256];
} FpGtkProbeResult;

/* Launches the full FlowPilot native GTK3 desktop window and enters gtk_main().
 * When auto_close_ms > 0, runs in verification probe mode: renders the full UI,
 * waits until mapped on X11, holds for auto_close_ms, populates probe_out, and exits cleanly. */
int fp_gtk_run_desktop(const char *app_title,
                       const char *data_dir,
                       const FpGuiCallbacks *callbacks,
                       void *user_data,
                       int auto_close_ms,
                       FpGtkProbeResult *probe_out);

#ifdef __cplusplus
}
#endif

#endif /* FLOWPILOT_GTK_UI_H */
