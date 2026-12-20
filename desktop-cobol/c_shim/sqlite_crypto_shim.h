#ifndef FLOWPILOT_SQLITE_CRYPTO_SHIM_H
#define FLOWPILOT_SQLITE_CRYPTO_SHIM_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct FpDb FpDb;

/* AES-256-GCM compatible with internal/crypto/crypto.go:
 * format: base64(12-byte random nonce || ciphertext || 16-byte tag)
 * Returns bytes written to out_buf (>=0), or -1 on error. */
int fp_aes_gcm_encrypt(const uint8_t *key32,
                       const char *plaintext,
                       char *out_buf,
                       size_t out_cap);

/* Decrypts base64([12B nonce | ciphertext | 16B tag]).
 * Non-base64 legacy inputs fall back to plaintext copy (matching Go behavior).
 * Returns bytes written to out_buf (>=0), or -1 on error. */
int fp_aes_gcm_decrypt(const uint8_t *key32,
                       const char *ciphertext_b64,
                       char *out_buf,
                       size_t out_cap);

/* Opens/initializes SQLite DB at db_path with WAL + mmap + cache tuning and
 * FlowPilot schema. Returns NULL on failure (error copied to err_buf). */
FpDb *fp_db_open(const char *db_path, char *err_buf, size_t err_cap);
void fp_db_close(FpDb *db);

/* Executes a write transaction wrapper. */
int fp_db_begin(FpDb *db, char *err_buf, size_t err_cap);
int fp_db_commit(FpDb *db, char *err_buf, size_t err_cap);
int fp_db_rollback(FpDb *db);

/* Inserts or updates a task record with all core FlowPilot columns. */
int fp_db_insert_task(FpDb *db,
                      const char *id,
                      const char *name,
                      const char *url,
                      const char *steps_json,
                      const char *batch_id,
                      const char *proxy_server,
                      const char *proxy_username_enc,
                      const char *proxy_password_enc,
                      const char *proxy_geo,
                      const char *proxy_protocol,
                      const char *proxy_fallback,
                      int proxy_unique,
                      int isolated_browser,
                      int skip_history_seed,
                      int priority,
                      const char *status,
                      int max_retries,
                      int timeout_seconds,
                      const char *tags_json,
                      const char *created_at,
                      char *err_buf,
                      size_t err_cap);

int fp_db_update_task_running(FpDb *db,
                              const char *id,
                              const char *assigned_proxy,
                              const char *assigned_proxy_geo,
                              int browser_pid,
                              const char *started_at,
                              char *err_buf,
                              size_t err_cap);

int fp_db_update_task_terminal(FpDb *db,
                               const char *id,
                               const char *status,
                               int retry_count,
                               int browser_pid,
                               const char *error_msg,
                               const char *result_json,
                               const char *completed_at,
                               char *err_buf,
                               size_t err_cap);

int fp_db_insert_batch_group(FpDb *db,
                             const char *id,
                             const char *flow_id,
                             const char *name,
                             int total,
                             const char *created_at,
                             char *err_buf,
                             size_t err_cap);

int fp_db_upsert_proxy(FpDb *db,
                       const char *id,
                       const char *server,
                       const char *protocol,
                       const char *username_enc,
                       const char *password_enc,
                       const char *geo,
                       const char *status,
                       int latency_ms,
                       double success_rate,
                       int total_used,
                       int max_rpm,
                       const char *created_at,
                       char *err_buf,
                       size_t err_cap);

int fp_db_update_proxy_health(FpDb *db,
                              const char *id,
                              const char *status,
                              int latency_ms,
                              const char *last_checked,
                              char *err_buf,
                              size_t err_cap);

int fp_db_increment_proxy_used(FpDb *db, const char *id);

int fp_db_insert_task_event(FpDb *db,
                            const char *id,
                            const char *task_id,
                            const char *batch_id,
                            const char *from_state,
                            const char *to_state,
                            const char *error_msg,
                            const char *timestamp);

/* Returns JSON array of all proxies (encrypted creds intact) allocated with malloc.
 * Caller must free via fp_free_string. */
char *fp_db_query_proxies_json(FpDb *db, char *err_buf, size_t err_cap);

/* Returns JSON array of recent tasks (limit <= 0 returns up to 500).
 * Caller must free via fp_free_string. */
char *fp_db_query_tasks_json(FpDb *db, int limit, char *err_buf, size_t err_cap);

/* Deletes all tasks & batch_groups & events cleanly (for clean benchmark resets). */
int fp_db_clear_tasks(FpDb *db);

/* Returns runtime summary JSON: {"total":..,"queued":..,"running":..,"completed":..,"failed":..,"proxies":..,"healthy_proxies":..}.
 * Caller must free via fp_free_string. */
char *fp_db_summary_json(FpDb *db);

void fp_free_string(char *s);

#ifdef __cplusplus
}
#endif

#endif /* FLOWPILOT_SQLITE_CRYPTO_SHIM_H */
