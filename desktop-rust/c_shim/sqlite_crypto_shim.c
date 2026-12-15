#include "sqlite_crypto_shim.h"

#include <ctype.h>
#include <openssl/evp.h>
#include <openssl/rand.h>
#include <sqlite3.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

struct FpDb {
    sqlite3 *conn;
    sqlite3_stmt *stmt_insert_task;
    sqlite3_stmt *stmt_update_running;
    sqlite3_stmt *stmt_update_terminal;
    sqlite3_stmt *stmt_insert_event;
    sqlite3_stmt *stmt_inc_proxy;
};

static void set_err(char *err_buf, size_t err_cap, const char *msg) {
    if (!err_buf || err_cap == 0) {
        return;
    }
    if (!msg) {
        err_buf[0] = '\0';
        return;
    }
    snprintf(err_buf, err_cap, "%s", msg);
}

int fp_aes_gcm_encrypt(const uint8_t *key32,
                       const char *plaintext,
                       char *out_buf,
                       size_t out_cap) {
    if (!key32 || !plaintext || !out_buf || out_cap == 0) {
        return -1;
    }
    size_t pt_len = strlen(plaintext);
    if (pt_len == 0) {
        out_buf[0] = '\0';
        return 0;
    }

    uint8_t nonce[12];
    if (RAND_bytes(nonce, sizeof(nonce)) != 1) {
        return -1;
    }

    size_t raw_cap = 12 + pt_len + 16;
    uint8_t *raw = (uint8_t *)malloc(raw_cap);
    if (!raw) {
        return -1;
    }
    memcpy(raw, nonce, 12);

    EVP_CIPHER_CTX *ctx = EVP_CIPHER_CTX_new();
    if (!ctx) {
        free(raw);
        return -1;
    }

    int len = 0;
    int ct_len = 0;
    int ok = 1;
    if (EVP_EncryptInit_ex(ctx, EVP_aes_256_gcm(), NULL, NULL, NULL) != 1 ||
        EVP_CIPHER_CTX_ctrl(ctx, EVP_CTRL_GCM_SET_IVLEN, 12, NULL) != 1 ||
        EVP_EncryptInit_ex(ctx, NULL, NULL, key32, nonce) != 1 ||
        EVP_EncryptUpdate(ctx, raw + 12, &len, (const uint8_t *)plaintext, (int)pt_len) != 1) {
        ok = 0;
    }
    ct_len = len;
    if (ok && EVP_EncryptFinal_ex(ctx, raw + 12 + ct_len, &len) != 1) {
        ok = 0;
    }
    ct_len += len;
    if (ok && EVP_CIPHER_CTX_ctrl(ctx, EVP_CTRL_GCM_GET_TAG, 16, raw + 12 + ct_len) != 1) {
        ok = 0;
    }
    EVP_CIPHER_CTX_free(ctx);

    if (!ok) {
        free(raw);
        return -1;
    }

    size_t total_raw = (size_t)(12 + ct_len + 16);
    size_t b64_needed = ((total_raw + 2) / 3) * 4 + 1;
    if (b64_needed > out_cap) {
        free(raw);
        return -1;
    }

    int encoded = EVP_EncodeBlock((uint8_t *)out_buf, raw, (int)total_raw);
    free(raw);
    if (encoded < 0 || (size_t)encoded >= out_cap) {
        return -1;
    }
    out_buf[encoded] = '\0';
    return encoded;
}

static int decode_b64_strict(const char *src, size_t src_len, uint8_t *dst, size_t *out_len) {
    if (src_len == 0 || (src_len % 4) != 0) {
        return -1;
    }
    for (size_t i = 0; i < src_len; i++) {
        unsigned char c = (unsigned char)src[i];
        int valid = isalnum(c) || c == '+' || c == '/' || (c == '=' && i >= src_len - 2);
        if (!valid) {
            return -1;
        }
    }
    size_t pad = 0;
    if (src[src_len - 1] == '=') pad++;
    if (src[src_len - 2] == '=') pad++;

    int dec_len = EVP_DecodeBlock(dst, (const uint8_t *)src, (int)src_len);
    if (dec_len < 0) {
        return -1;
    }
    if ((size_t)dec_len < pad) {
        return -1;
    }
    *out_len = (size_t)dec_len - pad;
    return 0;
}

int fp_aes_gcm_decrypt(const uint8_t *key32,
                       const char *ciphertext_b64,
                       char *out_buf,
                       size_t out_cap) {
    if (!key32 || !ciphertext_b64 || !out_buf || out_cap == 0) {
        return -1;
    }
    size_t in_len = strlen(ciphertext_b64);
    if (in_len == 0) {
        out_buf[0] = '\0';
        return 0;
    }

    uint8_t *raw = (uint8_t *)malloc(in_len + 4);
    if (!raw) {
        return -1;
    }
    size_t raw_len = 0;
    if (decode_b64_strict(ciphertext_b64, in_len, raw, &raw_len) != 0) {
        free(raw);
        /* Match Go internal/crypto/crypto.go legacy non-base64 fallback */
        if (in_len + 1 > out_cap) {
            return -1;
        }
        memcpy(out_buf, ciphertext_b64, in_len + 1);
        return (int)in_len;
    }

    if (raw_len < 12 + 16) {
        free(raw);
        return -1;
    }

    const uint8_t *nonce = raw;
    const uint8_t *ct = raw + 12;
    size_t ct_len = raw_len - 12 - 16;
    const uint8_t *tag = raw + 12 + ct_len;

    if (ct_len + 1 > out_cap) {
        free(raw);
        return -1;
    }

    EVP_CIPHER_CTX *ctx = EVP_CIPHER_CTX_new();
    if (!ctx) {
        free(raw);
        return -1;
    }

    int len = 0;
    int pt_len = 0;
    int ok = 1;
    if (EVP_DecryptInit_ex(ctx, EVP_aes_256_gcm(), NULL, NULL, NULL) != 1 ||
        EVP_CIPHER_CTX_ctrl(ctx, EVP_CTRL_GCM_SET_IVLEN, 12, NULL) != 1 ||
        EVP_DecryptInit_ex(ctx, NULL, NULL, key32, nonce) != 1) {
        ok = 0;
    }
    if (ok && ct_len > 0 &&
        EVP_DecryptUpdate(ctx, (uint8_t *)out_buf, &len, ct, (int)ct_len) != 1) {
        ok = 0;
    }
    pt_len = len;
    if (ok && EVP_CIPHER_CTX_ctrl(ctx, EVP_CTRL_GCM_SET_TAG, 16, (void *)tag) != 1) {
        ok = 0;
    }
    if (ok && EVP_DecryptFinal_ex(ctx, (uint8_t *)out_buf + pt_len, &len) != 1) {
        ok = 0;
    }
    pt_len += len;
    EVP_CIPHER_CTX_free(ctx);
    free(raw);

    if (!ok) {
        return -1;
    }
    out_buf[pt_len] = '\0';
    return pt_len;
}

static const char *SCHEMA_SQL =
    "PRAGMA journal_mode=WAL;"
    "PRAGMA busy_timeout=5000;"
    "PRAGMA synchronous=NORMAL;"
    "PRAGMA cache_size=-64000;"
    "PRAGMA mmap_size=268435456;"
    "PRAGMA temp_store=MEMORY;"
    "PRAGMA foreign_keys=ON;"
    "CREATE TABLE IF NOT EXISTS batch_groups ("
    "  id TEXT PRIMARY KEY,"
    "  flow_id TEXT NOT NULL DEFAULT '',"
    "  name TEXT NOT NULL DEFAULT '',"
    "  total INTEGER NOT NULL DEFAULT 0,"
    "  created_at TEXT NOT NULL"
    ");"
    "CREATE TABLE IF NOT EXISTS proxies ("
    "  id TEXT PRIMARY KEY,"
    "  server TEXT NOT NULL,"
    "  protocol TEXT NOT NULL DEFAULT 'http',"
    "  username TEXT NOT NULL DEFAULT '',"
    "  password TEXT NOT NULL DEFAULT '',"
    "  geo TEXT NOT NULL DEFAULT '',"
    "  status TEXT NOT NULL DEFAULT 'unknown',"
    "  latency INTEGER NOT NULL DEFAULT 0,"
    "  success_rate REAL NOT NULL DEFAULT 0,"
    "  total_used INTEGER NOT NULL DEFAULT 0,"
    "  max_requests_per_minute INTEGER NOT NULL DEFAULT 0,"
    "  last_checked TEXT,"
    "  created_at TEXT NOT NULL"
    ");"
    "CREATE TABLE IF NOT EXISTS tasks ("
    "  id TEXT PRIMARY KEY,"
    "  name TEXT NOT NULL,"
    "  url TEXT NOT NULL,"
    "  steps TEXT NOT NULL DEFAULT '[]',"
    "  batch_id TEXT NOT NULL DEFAULT '',"
    "  flow_id TEXT NOT NULL DEFAULT '',"
    "  proxy_server TEXT NOT NULL DEFAULT '',"
    "  proxy_username TEXT NOT NULL DEFAULT '',"
    "  proxy_password TEXT NOT NULL DEFAULT '',"
    "  proxy_geo TEXT NOT NULL DEFAULT '',"
    "  proxy_protocol TEXT NOT NULL DEFAULT '',"
    "  proxy_fallback TEXT NOT NULL DEFAULT '',"
    "  proxy_unique INTEGER NOT NULL DEFAULT 0,"
    "  isolated_browser INTEGER NOT NULL DEFAULT 0,"
    "  browser_profile_id TEXT NOT NULL DEFAULT '',"
    "  skip_history_seed INTEGER NOT NULL DEFAULT 0,"
    "  assigned_proxy TEXT NOT NULL DEFAULT '',"
    "  assigned_proxy_geo TEXT NOT NULL DEFAULT '',"
    "  browser_pid INTEGER NOT NULL DEFAULT 0,"
    "  priority INTEGER NOT NULL DEFAULT 5,"
    "  status TEXT NOT NULL DEFAULT 'pending',"
    "  retry_count INTEGER NOT NULL DEFAULT 0,"
    "  max_retries INTEGER NOT NULL DEFAULT 3,"
    "  timeout_seconds INTEGER NOT NULL DEFAULT 120,"
    "  error TEXT NOT NULL DEFAULT '',"
    "  result TEXT,"
    "  tags TEXT NOT NULL DEFAULT '[]',"
    "  logging_policy TEXT,"
    "  webhook_url TEXT NOT NULL DEFAULT '',"
    "  webhook_events TEXT NOT NULL DEFAULT '',"
    "  created_at TEXT NOT NULL,"
    "  started_at TEXT,"
    "  completed_at TEXT"
    ");"
    "CREATE TABLE IF NOT EXISTS task_events ("
    "  id TEXT PRIMARY KEY,"
    "  task_id TEXT NOT NULL,"
    "  batch_id TEXT NOT NULL DEFAULT '',"
    "  from_state TEXT NOT NULL,"
    "  to_state TEXT NOT NULL,"
    "  error TEXT NOT NULL DEFAULT '',"
    "  timestamp TEXT NOT NULL"
    ");"
    "CREATE INDEX IF NOT EXISTS idx_tasks_status_pri ON tasks(status, priority DESC, created_at ASC);"
    "CREATE INDEX IF NOT EXISTS idx_tasks_batch_id ON tasks(batch_id);"
    "CREATE INDEX IF NOT EXISTS idx_proxies_status ON proxies(status);";

FpDb *fp_db_open(const char *db_path, char *err_buf, size_t err_cap) {
    if (!db_path) {
        set_err(err_buf, err_cap, "null db_path");
        return NULL;
    }

    FpDb *db = (FpDb *)calloc(1, sizeof(FpDb));
    if (!db) {
        set_err(err_buf, err_cap, "out of memory");
        return NULL;
    }

    int rc = sqlite3_open_v2(
        db_path,
        &db->conn,
        SQLITE_OPEN_READWRITE | SQLITE_OPEN_CREATE | SQLITE_OPEN_FULLMUTEX,
        NULL);
    if (rc != SQLITE_OK) {
        set_err(err_buf, err_cap, db->conn ? sqlite3_errmsg(db->conn) : "sqlite3_open_v2 failed");
        fp_db_close(db);
        return NULL;
    }

    char *sql_err = NULL;
    rc = sqlite3_exec(db->conn, SCHEMA_SQL, NULL, NULL, &sql_err);
    if (rc != SQLITE_OK) {
        set_err(err_buf, err_cap, sql_err ? sql_err : "schema exec failed");
        sqlite3_free(sql_err);
        fp_db_close(db);
        return NULL;
    }

    const char *sql_insert_task =
        "INSERT OR REPLACE INTO tasks ("
        "  id, name, url, steps, batch_id, proxy_server, proxy_username, proxy_password,"
        "  proxy_geo, proxy_protocol, proxy_fallback, proxy_unique, isolated_browser,"
        "  skip_history_seed, priority, status, max_retries, timeout_seconds, tags, created_at"
        ") VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?);";
    if (sqlite3_prepare_v2(db->conn, sql_insert_task, -1, &db->stmt_insert_task, NULL) != SQLITE_OK) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        fp_db_close(db);
        return NULL;
    }

    const char *sql_upd_run =
        "UPDATE tasks SET status='running', assigned_proxy=?, assigned_proxy_geo=?, browser_pid=?, started_at=? WHERE id=?;";
    if (sqlite3_prepare_v2(db->conn, sql_upd_run, -1, &db->stmt_update_running, NULL) != SQLITE_OK) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        fp_db_close(db);
        return NULL;
    }

    const char *sql_upd_term =
        "UPDATE tasks SET status=?, retry_count=?, browser_pid=?, error=?, result=?, completed_at=? WHERE id=?;";
    if (sqlite3_prepare_v2(db->conn, sql_upd_term, -1, &db->stmt_update_terminal, NULL) != SQLITE_OK) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        fp_db_close(db);
        return NULL;
    }

    const char *sql_event =
        "INSERT OR IGNORE INTO task_events (id, task_id, batch_id, from_state, to_state, error, timestamp) "
        "VALUES (?,?,?,?,?,?,?);";
    if (sqlite3_prepare_v2(db->conn, sql_event, -1, &db->stmt_insert_event, NULL) != SQLITE_OK) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        fp_db_close(db);
        return NULL;
    }

    const char *sql_inc = "UPDATE proxies SET total_used = total_used + 1 WHERE id = ?;";
    if (sqlite3_prepare_v2(db->conn, sql_inc, -1, &db->stmt_inc_proxy, NULL) != SQLITE_OK) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        fp_db_close(db);
        return NULL;
    }

    return db;
}

void fp_db_close(FpDb *db) {
    if (!db) return;
    if (db->stmt_insert_task) sqlite3_finalize(db->stmt_insert_task);
    if (db->stmt_update_running) sqlite3_finalize(db->stmt_update_running);
    if (db->stmt_update_terminal) sqlite3_finalize(db->stmt_update_terminal);
    if (db->stmt_insert_event) sqlite3_finalize(db->stmt_insert_event);
    if (db->stmt_inc_proxy) sqlite3_finalize(db->stmt_inc_proxy);
    if (db->conn) sqlite3_close_v2(db->conn);
    free(db);
}

static int exec_simple(FpDb *db, const char *sql, char *err_buf, size_t err_cap) {
    char *sql_err = NULL;
    int rc = sqlite3_exec(db->conn, sql, NULL, NULL, &sql_err);
    if (rc != SQLITE_OK) {
        set_err(err_buf, err_cap, sql_err ? sql_err : sqlite3_errmsg(db->conn));
        sqlite3_free(sql_err);
        return -1;
    }
    return 0;
}

int fp_db_begin(FpDb *db, char *err_buf, size_t err_cap) {
    return db ? exec_simple(db, "BEGIN IMMEDIATE;", err_buf, err_cap) : -1;
}

int fp_db_commit(FpDb *db, char *err_buf, size_t err_cap) {
    return db ? exec_simple(db, "COMMIT;", err_buf, err_cap) : -1;
}

int fp_db_rollback(FpDb *db) {
    return db ? exec_simple(db, "ROLLBACK;", NULL, 0) : -1;
}

static const char *nz(const char *s) { return s ? s : ""; }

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
                      size_t err_cap) {
    if (!db || !db->stmt_insert_task) return -1;
    sqlite3_mutex_enter(sqlite3_db_mutex(db->conn));
    sqlite3_stmt *s = db->stmt_insert_task;
    sqlite3_reset(s);
    sqlite3_clear_bindings(s);

    sqlite3_bind_text(s, 1, nz(id), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 2, nz(name), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 3, nz(url), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 4, steps_json ? steps_json : "[]", -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 5, nz(batch_id), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 6, nz(proxy_server), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 7, nz(proxy_username_enc), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 8, nz(proxy_password_enc), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 9, nz(proxy_geo), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 10, nz(proxy_protocol), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 11, nz(proxy_fallback), -1, SQLITE_TRANSIENT);
    sqlite3_bind_int(s, 12, proxy_unique ? 1 : 0);
    sqlite3_bind_int(s, 13, isolated_browser ? 1 : 0);
    sqlite3_bind_int(s, 14, skip_history_seed ? 1 : 0);
    sqlite3_bind_int(s, 15, priority);
    sqlite3_bind_text(s, 16, status ? status : "queued", -1, SQLITE_TRANSIENT);
    sqlite3_bind_int(s, 17, max_retries);
    sqlite3_bind_int(s, 18, timeout_seconds);
    sqlite3_bind_text(s, 19, tags_json ? tags_json : "[]", -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 20, nz(created_at), -1, SQLITE_TRANSIENT);

    int rc = sqlite3_step(s);
    if (rc != SQLITE_DONE) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        sqlite3_mutex_leave(sqlite3_db_mutex(db->conn));
        return -1;
    }
    sqlite3_mutex_leave(sqlite3_db_mutex(db->conn));
    return 0;
}

int fp_db_update_task_running(FpDb *db,
                              const char *id,
                              const char *assigned_proxy,
                              const char *assigned_proxy_geo,
                              int browser_pid,
                              const char *started_at,
                              char *err_buf,
                              size_t err_cap) {
    if (!db || !db->stmt_update_running) return -1;
    sqlite3_mutex_enter(sqlite3_db_mutex(db->conn));
    sqlite3_stmt *s = db->stmt_update_running;
    sqlite3_reset(s);
    sqlite3_clear_bindings(s);

    sqlite3_bind_text(s, 1, nz(assigned_proxy), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 2, nz(assigned_proxy_geo), -1, SQLITE_TRANSIENT);
    sqlite3_bind_int(s, 3, browser_pid);
    sqlite3_bind_text(s, 4, nz(started_at), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 5, nz(id), -1, SQLITE_TRANSIENT);

    int rc = sqlite3_step(s);
    if (rc != SQLITE_DONE) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        sqlite3_mutex_leave(sqlite3_db_mutex(db->conn));
        return -1;
    }
    sqlite3_mutex_leave(sqlite3_db_mutex(db->conn));
    return 0;
}

int fp_db_update_task_terminal(FpDb *db,
                               const char *id,
                               const char *status,
                               int retry_count,
                               int browser_pid,
                               const char *error_msg,
                               const char *result_json,
                               const char *completed_at,
                               char *err_buf,
                               size_t err_cap) {
    if (!db || !db->stmt_update_terminal) return -1;
    sqlite3_mutex_enter(sqlite3_db_mutex(db->conn));
    sqlite3_stmt *s = db->stmt_update_terminal;
    sqlite3_reset(s);
    sqlite3_clear_bindings(s);

    sqlite3_bind_text(s, 1, nz(status), -1, SQLITE_TRANSIENT);
    sqlite3_bind_int(s, 2, retry_count);
    sqlite3_bind_int(s, 3, browser_pid);
    sqlite3_bind_text(s, 4, nz(error_msg), -1, SQLITE_TRANSIENT);
    if (result_json && result_json[0] != '\0') {
        sqlite3_bind_text(s, 5, result_json, -1, SQLITE_TRANSIENT);
    } else {
        sqlite3_bind_null(s, 5);
    }
    sqlite3_bind_text(s, 6, nz(completed_at), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 7, nz(id), -1, SQLITE_TRANSIENT);

    int rc = sqlite3_step(s);
    if (rc != SQLITE_DONE) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        sqlite3_mutex_leave(sqlite3_db_mutex(db->conn));
        return -1;
    }
    sqlite3_mutex_leave(sqlite3_db_mutex(db->conn));
    return 0;
}

int fp_db_insert_batch_group(FpDb *db,
                             const char *id,
                             const char *flow_id,
                             const char *name,
                             int total,
                             const char *created_at,
                             char *err_buf,
                             size_t err_cap) {
    if (!db) return -1;
    const char *sql = "INSERT OR REPLACE INTO batch_groups (id, flow_id, name, total, created_at) VALUES (?,?,?,?,?);";
    sqlite3_stmt *s = NULL;
    if (sqlite3_prepare_v2(db->conn, sql, -1, &s, NULL) != SQLITE_OK) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        return -1;
    }
    sqlite3_bind_text(s, 1, nz(id), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 2, nz(flow_id), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 3, nz(name), -1, SQLITE_TRANSIENT);
    sqlite3_bind_int(s, 4, total);
    sqlite3_bind_text(s, 5, nz(created_at), -1, SQLITE_TRANSIENT);
    int rc = sqlite3_step(s);
    if (rc != SQLITE_DONE) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        sqlite3_finalize(s);
        return -1;
    }
    sqlite3_finalize(s);
    return 0;
}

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
                       size_t err_cap) {
    if (!db) return -1;
    const char *sql =
        "INSERT OR REPLACE INTO proxies ("
        "  id, server, protocol, username, password, geo, status, latency, success_rate, total_used, max_requests_per_minute, created_at"
        ") VALUES (?,?,?,?,?,?,?,?,?,?,?,?);";
    sqlite3_stmt *s = NULL;
    if (sqlite3_prepare_v2(db->conn, sql, -1, &s, NULL) != SQLITE_OK) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        return -1;
    }
    sqlite3_bind_text(s, 1, nz(id), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 2, nz(server), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 3, protocol ? protocol : "http", -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 4, nz(username_enc), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 5, nz(password_enc), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 6, nz(geo), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 7, status ? status : "healthy", -1, SQLITE_TRANSIENT);
    sqlite3_bind_int(s, 8, latency_ms);
    sqlite3_bind_double(s, 9, success_rate);
    sqlite3_bind_int(s, 10, total_used);
    sqlite3_bind_int(s, 11, max_rpm);
    sqlite3_bind_text(s, 12, nz(created_at), -1, SQLITE_TRANSIENT);
    int rc = sqlite3_step(s);
    if (rc != SQLITE_DONE) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        sqlite3_finalize(s);
        return -1;
    }
    sqlite3_finalize(s);
    return 0;
}

int fp_db_update_proxy_health(FpDb *db,
                              const char *id,
                              const char *status,
                              int latency_ms,
                              const char *last_checked,
                              char *err_buf,
                              size_t err_cap) {
    if (!db) return -1;
    const char *sql = "UPDATE proxies SET status=?, latency=?, last_checked=? WHERE id=?;";
    sqlite3_stmt *s = NULL;
    if (sqlite3_prepare_v2(db->conn, sql, -1, &s, NULL) != SQLITE_OK) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        return -1;
    }
    sqlite3_bind_text(s, 1, nz(status), -1, SQLITE_TRANSIENT);
    sqlite3_bind_int(s, 2, latency_ms);
    sqlite3_bind_text(s, 3, nz(last_checked), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 4, nz(id), -1, SQLITE_TRANSIENT);
    int rc = sqlite3_step(s);
    if (rc != SQLITE_DONE) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        sqlite3_finalize(s);
        return -1;
    }
    sqlite3_finalize(s);
    return 0;
}

int fp_db_increment_proxy_used(FpDb *db, const char *id) {
    if (!db || !db->stmt_inc_proxy) return -1;
    sqlite3_mutex_enter(sqlite3_db_mutex(db->conn));
    sqlite3_reset(db->stmt_inc_proxy);
    sqlite3_clear_bindings(db->stmt_inc_proxy);
    sqlite3_bind_text(db->stmt_inc_proxy, 1, nz(id), -1, SQLITE_TRANSIENT);
    int rc = sqlite3_step(db->stmt_inc_proxy);
    sqlite3_mutex_leave(sqlite3_db_mutex(db->conn));
    return (rc == SQLITE_DONE) ? 0 : -1;
}

int fp_db_insert_task_event(FpDb *db,
                            const char *id,
                            const char *task_id,
                            const char *batch_id,
                            const char *from_state,
                            const char *to_state,
                            const char *error_msg,
                            const char *timestamp) {
    if (!db || !db->stmt_insert_event) return -1;
    sqlite3_mutex_enter(sqlite3_db_mutex(db->conn));
    sqlite3_stmt *s = db->stmt_insert_event;
    sqlite3_reset(s);
    sqlite3_clear_bindings(s);
    sqlite3_bind_text(s, 1, nz(id), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 2, nz(task_id), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 3, nz(batch_id), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 4, nz(from_state), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 5, nz(to_state), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 6, nz(error_msg), -1, SQLITE_TRANSIENT);
    sqlite3_bind_text(s, 7, nz(timestamp), -1, SQLITE_TRANSIENT);
    int rc = sqlite3_step(s);
    sqlite3_mutex_leave(sqlite3_db_mutex(db->conn));
    return (rc == SQLITE_DONE) ? 0 : -1;
}

typedef struct {
    char *data;
    size_t len;
    size_t cap;
} StrBuf;

static int sb_append_n(StrBuf *sb, const char *s, size_t n) {
    if (sb->len + n + 1 > sb->cap) {
        size_t next = sb->cap ? sb->cap * 2 : 4096;
        while (next < sb->len + n + 1) next *= 2;
        char *p = (char *)realloc(sb->data, next);
        if (!p) return -1;
        sb->data = p;
        sb->cap = next;
    }
    memcpy(sb->data + sb->len, s, n);
    sb->len += n;
    sb->data[sb->len] = '\0';
    return 0;
}

static int sb_append(StrBuf *sb, const char *s) {
    return sb_append_n(sb, s, strlen(s));
}

static int sb_append_json_str(StrBuf *sb, const char *s) {
    if (sb_append(sb, "\"") != 0) return -1;
    if (s) {
        for (const unsigned char *p = (const unsigned char *)s; *p; p++) {
            char esc[8];
            if (*p == '"') sb_append(sb, "\\\"");
            else if (*p == '\\') sb_append(sb, "\\\\");
            else if (*p == '\n') sb_append(sb, "\\n");
            else if (*p == '\r') sb_append(sb, "\\r");
            else if (*p == '\t') sb_append(sb, "\\t");
            else if (*p < 0x20) {
                snprintf(esc, sizeof(esc), "\\u%04x", *p);
                sb_append(sb, esc);
            } else {
                sb_append_n(sb, (const char *)p, 1);
            }
        }
    }
    return sb_append(sb, "\"");
}

static const char *col_txt(sqlite3_stmt *s, int idx) {
    const unsigned char *t = sqlite3_column_text(s, idx);
    return t ? (const char *)t : "";
}

char *fp_db_query_proxies_json(FpDb *db, char *err_buf, size_t err_cap) {
    if (!db) return NULL;
    const char *sql =
        "SELECT id, server, protocol, username, password, geo, status, latency, success_rate, total_used, max_requests_per_minute "
        "FROM proxies ORDER BY created_at ASC, id ASC;";
    sqlite3_stmt *s = NULL;
    if (sqlite3_prepare_v2(db->conn, sql, -1, &s, NULL) != SQLITE_OK) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        return NULL;
    }
    StrBuf sb = {0};
    sb_append(&sb, "[");
    int first = 1;
    while (sqlite3_step(s) == SQLITE_ROW) {
        char num[128];
        if (!first) sb_append(&sb, ",");
        first = 0;
        sb_append(&sb, "{\"id\":"); sb_append_json_str(&sb, col_txt(s, 0));
        sb_append(&sb, ",\"server\":"); sb_append_json_str(&sb, col_txt(s, 1));
        sb_append(&sb, ",\"protocol\":"); sb_append_json_str(&sb, col_txt(s, 2));
        sb_append(&sb, ",\"username\":"); sb_append_json_str(&sb, col_txt(s, 3));
        sb_append(&sb, ",\"password\":"); sb_append_json_str(&sb, col_txt(s, 4));
        sb_append(&sb, ",\"geo\":"); sb_append_json_str(&sb, col_txt(s, 5));
        sb_append(&sb, ",\"status\":"); sb_append_json_str(&sb, col_txt(s, 6));
        snprintf(num, sizeof(num), ",\"latency\":%d,\"success_rate\":%.4f,\"total_used\":%d,\"max_requests_per_minute\":%d}",
                 sqlite3_column_int(s, 7),
                 sqlite3_column_double(s, 8),
                 sqlite3_column_int(s, 9),
                 sqlite3_column_int(s, 10));
        sb_append(&sb, num);
    }
    sqlite3_finalize(s);
    sb_append(&sb, "]");
    return sb.data;
}

char *fp_db_query_tasks_json(FpDb *db, int limit, char *err_buf, size_t err_cap) {
    if (!db) return NULL;
    if (limit <= 0) limit = 500;
    const char *sql =
        "SELECT id, name, url, steps, batch_id, proxy_server, proxy_geo, proxy_protocol, proxy_fallback, "
        "       proxy_unique, isolated_browser, skip_history_seed, assigned_proxy, browser_pid, priority, "
        "       status, retry_count, max_retries, timeout_seconds, error, IFNULL(result,''), created_at "
        "FROM tasks ORDER BY priority DESC, created_at DESC LIMIT ?;";
    sqlite3_stmt *s = NULL;
    if (sqlite3_prepare_v2(db->conn, sql, -1, &s, NULL) != SQLITE_OK) {
        set_err(err_buf, err_cap, sqlite3_errmsg(db->conn));
        return NULL;
    }
    sqlite3_bind_int(s, 1, limit);
    StrBuf sb = {0};
    sb_append(&sb, "[");
    int first = 1;
    while (sqlite3_step(s) == SQLITE_ROW) {
        char num[256];
        if (!first) sb_append(&sb, ",");
        first = 0;
        sb_append(&sb, "{\"id\":"); sb_append_json_str(&sb, col_txt(s, 0));
        sb_append(&sb, ",\"name\":"); sb_append_json_str(&sb, col_txt(s, 1));
        sb_append(&sb, ",\"url\":"); sb_append_json_str(&sb, col_txt(s, 2));
        sb_append(&sb, ",\"steps_json\":"); sb_append_json_str(&sb, col_txt(s, 3));
        sb_append(&sb, ",\"batch_id\":"); sb_append_json_str(&sb, col_txt(s, 4));
        sb_append(&sb, ",\"proxy_server\":"); sb_append_json_str(&sb, col_txt(s, 5));
        sb_append(&sb, ",\"proxy_geo\":"); sb_append_json_str(&sb, col_txt(s, 6));
        sb_append(&sb, ",\"proxy_protocol\":"); sb_append_json_str(&sb, col_txt(s, 7));
        sb_append(&sb, ",\"proxy_fallback\":"); sb_append_json_str(&sb, col_txt(s, 8));
        snprintf(num, sizeof(num), ",\"proxy_unique\":%s,\"isolated_browser\":%s,\"skip_history_seed\":%s",
                 sqlite3_column_int(s, 9) ? "true" : "false",
                 sqlite3_column_int(s, 10) ? "true" : "false",
                 sqlite3_column_int(s, 11) ? "true" : "false");
        sb_append(&sb, num);
        sb_append(&sb, ",\"assigned_proxy\":"); sb_append_json_str(&sb, col_txt(s, 12));
        snprintf(num, sizeof(num), ",\"browser_pid\":%d,\"priority\":%d",
                 sqlite3_column_int(s, 13), sqlite3_column_int(s, 14));
        sb_append(&sb, num);
        sb_append(&sb, ",\"status\":"); sb_append_json_str(&sb, col_txt(s, 15));
        snprintf(num, sizeof(num), ",\"retry_count\":%d,\"max_retries\":%d,\"timeout_seconds\":%d",
                 sqlite3_column_int(s, 16), sqlite3_column_int(s, 17), sqlite3_column_int(s, 18));
        sb_append(&sb, num);
        sb_append(&sb, ",\"error\":"); sb_append_json_str(&sb, col_txt(s, 19));
        sb_append(&sb, ",\"result_json\":"); sb_append_json_str(&sb, col_txt(s, 20));
        sb_append(&sb, ",\"created_at\":"); sb_append_json_str(&sb, col_txt(s, 21));
        sb_append(&sb, "}");
    }
    sqlite3_finalize(s);
    sb_append(&sb, "]");
    return sb.data;
}

int fp_db_clear_tasks(FpDb *db) {
    if (!db) return -1;
    return exec_simple(db, "DELETE FROM task_events; DELETE FROM tasks; DELETE FROM batch_groups;", NULL, 0);
}

char *fp_db_summary_json(FpDb *db) {
    if (!db) return NULL;
    const char *sql =
        "SELECT "
        " (SELECT COUNT(*) FROM tasks),"
        " (SELECT COUNT(*) FROM tasks WHERE status IN ('pending','queued','retrying')),"
        " (SELECT COUNT(*) FROM tasks WHERE status='running'),"
        " (SELECT COUNT(*) FROM tasks WHERE status='completed'),"
        " (SELECT COUNT(*) FROM tasks WHERE status='failed'),"
        " (SELECT COUNT(*) FROM proxies),"
        " (SELECT COUNT(*) FROM proxies WHERE status='healthy');";
    sqlite3_stmt *s = NULL;
    if (sqlite3_prepare_v2(db->conn, sql, -1, &s, NULL) != SQLITE_OK) {
        return NULL;
    }
    char *out = (char *)malloc(256);
    if (out && sqlite3_step(s) == SQLITE_ROW) {
        snprintf(out, 256,
                 "{\"total\":%d,\"queued\":%d,\"running\":%d,\"completed\":%d,\"failed\":%d,\"proxies\":%d,\"healthy_proxies\":%d}",
                 sqlite3_column_int(s, 0),
                 sqlite3_column_int(s, 1),
                 sqlite3_column_int(s, 2),
                 sqlite3_column_int(s, 3),
                 sqlite3_column_int(s, 4),
                 sqlite3_column_int(s, 5),
                 sqlite3_column_int(s, 6));
    } else if (out) {
        snprintf(out, 256, "{\"total\":0}");
    }
    sqlite3_finalize(s);
    return out;
}

void fp_free_string(char *s) {
    free(s);
}
