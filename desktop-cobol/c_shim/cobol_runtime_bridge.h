#ifndef FLOWPILOT_COBOL_RUNTIME_BRIDGE_H
#define FLOWPILOT_COBOL_RUNTIME_BRIDGE_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/* C -> COBOL exported entrypoints (all BY REFERENCE for standard GnuCOBOL ABI) */
extern int FPPROXYCLEAR(void);
extern int FPPROXYADD(const char *id,
                      const char *server,
                      const char *proto,
                      const char *user,
                      const char *pass,
                      const char *geo,
                      const char *status);
extern int FPPROXYRESERVE(const char *task_id,
                          const char *geo,
                          const int *unique_mode,
                          int *out_idx,
                          char *out_server,
                          char *out_proto,
                          char *out_user,
                          char *out_pass);
extern int FPPROXYRELEASE(const int *proxy_idx);

extern int FPQUEUERESET(void);
extern int FPQUEUEENQUEUE(const char *id,
                          const char *name,
                          const char *url,
                          const char *wait_sel,
                          const char *extract_sel,
                          const int *priority);
extern int FPQUEUEDEQUEUE(const char *geo,
                          const int *unique_mode,
                          int *out_task_idx,
                          int *out_proxy_idx,
                          char *out_task_id,
                          char *out_url,
                          char *out_wait_sel,
                          char *out_extract_sel,
                          char *out_p_server,
                          char *out_p_proto,
                          char *out_p_user,
                          char *out_p_pass);
extern int FPQUEUECOMPLETE(const int *task_idx,
                           const int *proxy_idx,
                           const int *ok,
                           const int *pid,
                           const int *launch_ms,
                           const int *total_ms,
                           const char *extracted,
                           const char *err_msg);

/* C services called from COBOL (BY REFERENCE args) */
int fp_c_init_runtime(const char *data_dir);
void fp_c_shutdown_runtime(void);
int fp_c_load_proxies_into_cobol(void);
int fp_c_import_proxies_json_file(const char *proxies_json_path);
int fp_c_save_batch_to_sqlite(const char *batch_id,
                              const char *batch_name,
                              const int *task_count,
                              const char *url_base,
                              const int *unique_proxy);
int fp_c_run_cobol_parallel_pool(const int *task_count,
                                 const int *launch_slots,
                                 const int *use_unique_proxy,
                                 const int *headless,
                                 const int *json_output,
                                 const char *proxies_file);
int fp_c_run_cobol_gui(const int *hold_ms, const int *json_probe);
long long fp_c_mono_ns(void);
void fp_c_print_microbench_json(const int *tasks,
                                const int *proxies,
                                const double *db_ms,
                                const double *cobol_lease_ms);
int fp_c_get_cli_arg_info(char *out_data_dir,
                          char *out_mode,
                          int *out_tasks,
                          int *out_slots,
                          char *out_url_base,
                          char *out_proxies_file,
                          int *out_headless,
                          int *out_json,
                          int *out_hold_ms);

#ifdef __cplusplus
}
#endif

#endif /* FLOWPILOT_COBOL_RUNTIME_BRIDGE_H */
