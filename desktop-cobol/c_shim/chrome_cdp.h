#ifndef FLOWPILOT_COBOL_CHROME_CDP_H
#define FLOWPILOT_COBOL_CHROME_CDP_H

#ifdef __cplusplus
extern "C" {
#endif

typedef struct {
    int ok;
    int pid;
    long launch_ms;
    long total_ms;
    char extracted[512];
    char error[512];
} FpChromeRunResult;

int fp_chrome_run_cdp_task(const char *task_id,
                           const char *url,
                           const char *wait_selector,
                           const char *extract_selector,
                           const char *proxy_url,
                           int headless,
                           int lean_flags,
                           int timeout_sec,
                           FpChromeRunResult *out);

#ifdef __cplusplus
}
#endif

#endif /* FLOWPILOT_COBOL_CHROME_CDP_H */
