#include "gtk_ui.h"

#include <gdk/gdkx.h>
#include <gtk/gtk.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

typedef struct {
    const FpGuiCallbacks *cb;
    void *user_data;

    GtkWidget *window;
    GtkWidget *status_label;
    GtkListStore *tasks_store;
    GtkListStore *proxies_store;

    /* Batch tab inputs */
    GtkWidget *entry_batch_name;
    GtkWidget *spin_batch_count;
    GtkWidget *entry_url_base;
    GtkWidget *chk_unique_proxy;
    GtkWidget *chk_isolated;
    GtkWidget *spin_launch_slots;
    GtkWidget *chk_headless;

    /* Runtime config inputs */
    GtkWidget *spin_cfg_qconc;
    GtkWidget *spin_cfg_slots;
    GtkWidget *chk_cfg_proc;
    GtkWidget *chk_cfg_uniq;
    GtkWidget *chk_cfg_headless;
    GtkWidget *chk_cfg_lean;
    GtkWidget *chk_cfg_skip_seed;

    /* Observability labels */
    GtkWidget *lbl_metrics_detail;
    GtkTextBuffer *bench_output_buf;

    /* Probe tracking */
    int auto_close_ms;
    double t_start_ms;
    double t_mapped_ms;
    int mapped_seen;
    FpGtkProbeResult *probe_out;
} FpGuiApp;

static double now_mono_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (double)ts.tv_sec * 1000.0 + (double)ts.tv_nsec / 1e6;
}

static void read_self_proc_stats(long *rss_kb, long *vm_kb, int *threads) {
    *rss_kb = 0;
    *vm_kb = 0;
    *threads = 1;
    FILE *f = fopen("/proc/self/status", "r");
    if (!f) return;
    char line[256];
    while (fgets(line, sizeof(line), f)) {
        if (strncmp(line, "VmRSS:", 6) == 0) {
            sscanf(line + 6, "%ld", rss_kb);
        } else if (strncmp(line, "VmSize:", 7) == 0) {
            sscanf(line + 7, "%ld", vm_kb);
        } else if (strncmp(line, "Threads:", 8) == 0) {
            sscanf(line + 8, "%d", threads);
        }
    }
    fclose(f);
}

/* Minimal JSON string field extractor for flat display objects without pulling extra libs into C shim */
static void extract_json_str(const char *obj_start, const char *obj_end, const char *key, char *out, size_t cap) {
    out[0] = '\0';
    char pat[96];
    snprintf(pat, sizeof(pat), "\"%s\":", key);
    const char *p = strstr(obj_start, pat);
    if (!p || p >= obj_end) return;
    p += strlen(pat);
    while (p < obj_end && (*p == ' ' || *p == '\t')) p++;
    if (p >= obj_end) return;
    if (*p == '"') {
        p++;
        size_t i = 0;
        while (p < obj_end && *p != '"' && i + 1 < cap) {
            if (*p == '\\' && (p + 1) < obj_end) {
                p++;
            }
            out[i++] = *p++;
        }
        out[i] = '\0';
    } else {
        size_t i = 0;
        while (p < obj_end && *p != ',' && *p != '}' && *p != ']' && i + 1 < cap) {
            out[i++] = *p++;
        }
        out[i] = '\0';
    }
}

static void refresh_tasks_store(FpGuiApp *app) {
    if (!app->cb || !app->cb->get_tasks_json) return;
    char *json = app->cb->get_tasks_json(app->user_data);
    if (!json) return;

    gtk_list_store_clear(app->tasks_store);
    const char *p = json;
    while ((p = strchr(p, '{')) != NULL) {
        const char *end = strchr(p + 1, '}');
        if (!end) break;
        char id[64], name[128], url[256], status[32], pri[16], proxy[128], pid[32], err[256];
        extract_json_str(p, end, "id", id, sizeof(id));
        extract_json_str(p, end, "name", name, sizeof(name));
        extract_json_str(p, end, "url", url, sizeof(url));
        extract_json_str(p, end, "status", status, sizeof(status));
        extract_json_str(p, end, "priority", pri, sizeof(pri));
        extract_json_str(p, end, "assigned_proxy", proxy, sizeof(proxy));
        extract_json_str(p, end, "browser_pid", pid, sizeof(pid));
        extract_json_str(p, end, "error", err, sizeof(err));

        GtkTreeIter iter;
        gtk_list_store_append(app->tasks_store, &iter);
        gtk_list_store_set(app->tasks_store, &iter,
                           0, id,
                           1, name,
                           2, url,
                           3, status,
                           4, pri,
                           5, proxy,
                           6, pid,
                           7, err,
                           -1);
        p = end + 1;
    }
    if (app->cb->free_str) app->cb->free_str(json);
}

static void refresh_proxies_store(FpGuiApp *app) {
    if (!app->cb || !app->cb->get_proxies_json) return;
    char *json = app->cb->get_proxies_json(app->user_data);
    if (!json) return;

    gtk_list_store_clear(app->proxies_store);
    const char *p = json;
    while ((p = strchr(p, '{')) != NULL) {
        const char *end = strchr(p + 1, '}');
        if (!end) break;
        char id[64], server[128], proto[24], masked[32], geo[24], status[24], used[24];
        extract_json_str(p, end, "id", id, sizeof(id));
        extract_json_str(p, end, "server", server, sizeof(server));
        extract_json_str(p, end, "protocol", proto, sizeof(proto));
        extract_json_str(p, end, "auth_masked", masked, sizeof(masked));
        extract_json_str(p, end, "geo", geo, sizeof(geo));
        extract_json_str(p, end, "status", status, sizeof(status));
        extract_json_str(p, end, "total_used", used, sizeof(used));

        GtkTreeIter iter;
        gtk_list_store_append(app->proxies_store, &iter);
        gtk_list_store_set(app->proxies_store, &iter,
                           0, id,
                           1, server,
                           2, proto,
                           3, masked[0] ? masked : "none",
                           4, geo,
                           5, status,
                           6, used,
                           -1);
        p = end + 1;
    }
    if (app->cb->free_str) app->cb->free_str(json);
}

static void refresh_metrics(FpGuiApp *app) {
    long rss = 0, vm = 0;
    int threads = 1;
    read_self_proc_stats(&rss, &vm, &threads);

    char header[512];
    char *mjson = (app->cb && app->cb->get_metrics_json) ? app->cb->get_metrics_json(app->user_data) : NULL;
    if (mjson) {
        char queued[24], running[24], completed[24], failed[24], chrome_rss[32], chrome_pids[24];
        const char *end = mjson + strlen(mjson);
        extract_json_str(mjson, end, "queued", queued, sizeof(queued));
        extract_json_str(mjson, end, "running", running, sizeof(running));
        extract_json_str(mjson, end, "completed", completed, sizeof(completed));
        extract_json_str(mjson, end, "failed", failed, sizeof(failed));
        extract_json_str(mjson, end, "chrome_rss_mb", chrome_rss, sizeof(chrome_rss));
        extract_json_str(mjson, end, "active_chrome", chrome_pids, sizeof(chrome_pids));

        snprintf(header, sizeof(header),
                 "RSS: %.1f MB | Threads: %d | Queued: %s | Running: %s | Done: %s | Failed: %s | Chrome Tree: %s MB (%s PIDs)",
                 (double)rss / 1024.0, threads, queued, running, completed, failed,
                 chrome_rss[0] ? chrome_rss : "0.0", chrome_pids[0] ? chrome_pids : "0");
        gtk_label_set_text(GTK_LABEL(app->status_label), header);
        if (app->lbl_metrics_detail) {
            gtk_label_set_text(GTK_LABEL(app->lbl_metrics_detail), mjson);
        }
        if (app->cb->free_str) app->cb->free_str(mjson);
    } else {
        snprintf(header, sizeof(header), "RSS: %.1f MB | VM: %.1f MB | Threads: %d",
                 (double)rss / 1024.0, (double)vm / 1024.0, threads);
        gtk_label_set_text(GTK_LABEL(app->status_label), header);
    }
}

static gboolean on_tick_refresh(gpointer data) {
    FpGuiApp *app = (FpGuiApp *)data;
    refresh_metrics(app);
    refresh_tasks_store(app);
    refresh_proxies_store(app);
    return G_SOURCE_CONTINUE;
}

static void show_alert(GtkWidget *parent, GtkMessageType mtype, const char *title, const char *body) {
    GtkWidget *dlg = gtk_message_dialog_new(GTK_WINDOW(parent),
                                            GTK_DIALOG_DESTROY_WITH_PARENT,
                                            mtype,
                                            GTK_BUTTONS_OK,
                                            "%s: %s", title, body);
    gtk_dialog_run(GTK_DIALOG(dlg));
    gtk_widget_destroy(dlg);
}

static void on_refresh_clicked(GtkButton *btn, gpointer data) {
    (void)btn;
    FpGuiApp *app = (FpGuiApp *)data;
    refresh_metrics(app);
    refresh_tasks_store(app);
    refresh_proxies_store(app);
}

static void on_clear_tasks_clicked(GtkButton *btn, gpointer data) {
    (void)btn;
    FpGuiApp *app = (FpGuiApp *)data;
    if (app->cb && app->cb->clear_tasks) {
        app->cb->clear_tasks(app->user_data);
    }
    refresh_tasks_store(app);
    refresh_metrics(app);
}

static void on_launch_batch_clicked(GtkButton *btn, gpointer data) {
    (void)btn;
    FpGuiApp *app = (FpGuiApp *)data;
    if (!app->cb || !app->cb->launch_batch) return;

    const char *name = gtk_entry_get_text(GTK_ENTRY(app->entry_batch_name));
    int count = gtk_spin_button_get_value_as_int(GTK_SPIN_BUTTON(app->spin_batch_count));
    const char *url_base = gtk_entry_get_text(GTK_ENTRY(app->entry_url_base));
    int unique_proxy = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(app->chk_unique_proxy));
    int isolated = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(app->chk_isolated));
    int slots = gtk_spin_button_get_value_as_int(GTK_SPIN_BUTTON(app->spin_launch_slots));
    int headless = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(app->chk_headless));

    char err[256] = {0};
    if (app->cb->launch_batch(app->user_data, name, count, url_base, unique_proxy, isolated, slots, headless, err, sizeof(err)) != 0) {
        show_alert(app->window, GTK_MESSAGE_ERROR, "Batch Failed", err[0] ? err : "unknown error");
    } else {
        refresh_tasks_store(app);
        refresh_metrics(app);
    }
}

static void on_import_proxies_clicked(GtkButton *btn, gpointer data) {
    (void)btn;
    FpGuiApp *app = (FpGuiApp *)data;
    if (!app->cb || !app->cb->bulk_add_proxies) return;

    GtkWidget *dlg = gtk_dialog_new_with_buttons(
        "Bulk Import Proxies (one per line: proto://user:pass@host:port)",
        GTK_WINDOW(app->window),
        GTK_DIALOG_MODAL,
        "_Cancel", GTK_RESPONSE_CANCEL,
        "_Import", GTK_RESPONSE_OK,
        NULL);
    GtkWidget *area = gtk_dialog_get_content_area(GTK_DIALOG(dlg));
    GtkWidget *tv = gtk_text_view_new();
    gtk_widget_set_size_request(tv, 460, 180);
    gtk_container_add(GTK_CONTAINER(area), tv);
    gtk_widget_show_all(dlg);

    if (gtk_dialog_run(GTK_DIALOG(dlg)) == GTK_RESPONSE_OK) {
        GtkTextBuffer *buf = gtk_text_view_get_buffer(GTK_TEXT_VIEW(tv));
        GtkTextIter s, e;
        gtk_text_buffer_get_bounds(buf, &s, &e);
        gchar *txt = gtk_text_buffer_get_text(buf, &s, &e, FALSE);
        char err[256] = {0};
        if (app->cb->bulk_add_proxies(app->user_data, txt, err, sizeof(err)) != 0) {
            show_alert(app->window, GTK_MESSAGE_ERROR, "Import Failed", err);
        }
        g_free(txt);
        refresh_proxies_store(app);
    }
    gtk_widget_destroy(dlg);
}

static void on_check_proxies_clicked(GtkButton *btn, gpointer data) {
    (void)btn;
    FpGuiApp *app = (FpGuiApp *)data;
    if (!app->cb || !app->cb->check_proxies_health) return;
    char err[256] = {0};
    if (app->cb->check_proxies_health(app->user_data, err, sizeof(err)) != 0) {
        show_alert(app->window, GTK_MESSAGE_ERROR, "Health Check Failed", err);
    }
    refresh_proxies_store(app);
}

static void on_save_cfg_clicked(GtkButton *btn, gpointer data) {
    (void)btn;
    FpGuiApp *app = (FpGuiApp *)data;
    if (!app->cb || !app->cb->save_config) return;
    FpGuiConfig cfg;
    memset(&cfg, 0, sizeof(cfg));
    cfg.queue_concurrency = gtk_spin_button_get_value_as_int(GTK_SPIN_BUTTON(app->spin_cfg_qconc));
    cfg.chrome_launch_slots = gtk_spin_button_get_value_as_int(GTK_SPIN_BUTTON(app->spin_cfg_slots));
    cfg.process_per_task = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(app->chk_cfg_proc));
    cfg.unique_proxy_per_process = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(app->chk_cfg_uniq));
    cfg.headless = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(app->chk_cfg_headless));
    cfg.lean_flags = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(app->chk_cfg_lean));
    cfg.skip_history_seed = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(app->chk_cfg_skip_seed));
    if (app->cb->save_config(app->user_data, &cfg) != 0) {
        show_alert(app->window, GTK_MESSAGE_ERROR, "Save Failed", "could not save runtime config");
    } else {
        show_alert(app->window, GTK_MESSAGE_INFO, "Saved", "Runtime performance configuration applied");
    }
}

static void on_run_microbench_clicked(GtkButton *btn, gpointer data) {
    (void)btn;
    FpGuiApp *app = (FpGuiApp *)data;
    if (!app->cb || !app->cb->run_microbench) return;
    char *res = app->cb->run_microbench(app->user_data, 1000);
    if (res) {
        gtk_text_buffer_set_text(app->bench_output_buf, res, -1);
        if (app->cb->free_str) app->cb->free_str(res);
    }
}

static GtkWidget *make_col_tree(GtkListStore *store, const char **titles, int ncols) {
    GtkWidget *tv = gtk_tree_view_new_with_model(GTK_TREE_MODEL(store));
    for (int i = 0; i < ncols; i++) {
        GtkCellRenderer *r = gtk_cell_renderer_text_new();
        GtkTreeViewColumn *col = gtk_tree_view_column_new_with_attributes(titles[i], r, "text", i, NULL);
        gtk_tree_view_column_set_resizable(col, TRUE);
        gtk_tree_view_append_column(GTK_TREE_VIEW(tv), col);
    }
    return tv;
}

static gboolean on_window_mapped(GtkWidget *w, GdkEvent *ev, gpointer data) {
    (void)w;
    (void)ev;
    FpGuiApp *app = (FpGuiApp *)data;
    if (!app->mapped_seen) {
        app->mapped_seen = 1;
        app->t_mapped_ms = now_mono_ms();
    }
    return FALSE;
}

static gboolean on_probe_timeout(gpointer data) {
    FpGuiApp *app = (FpGuiApp *)data;
    if (app->probe_out) {
        long rss = 0, vm = 0;
        int th = 1;
        read_self_proc_stats(&rss, &vm, &th);
        GdkWindow *gw = gtk_widget_get_window(app->window);
        app->probe_out->xid = gw ? (unsigned long)GDK_WINDOW_XID(gw) : 0UL;
        app->probe_out->rss_kb = rss;
        app->probe_out->vm_kb = vm;
        app->probe_out->threads = th;
        app->probe_out->startup_ms = app->mapped_seen ? (app->t_mapped_ms - app->t_start_ms) : (now_mono_ms() - app->t_start_ms);
        app->probe_out->ok = app->mapped_seen ? 1 : 0;
        if (!app->probe_out->ok) {
            snprintf(app->probe_out->error, sizeof(app->probe_out->error), "window did not map within timeout");
        }
    }
    gtk_main_quit();
    return G_SOURCE_REMOVE;
}

int fp_gtk_run_desktop(const char *app_title,
                       const char *data_dir,
                       const FpGuiCallbacks *callbacks,
                       void *user_data,
                       int auto_close_ms,
                       FpGtkProbeResult *probe_out) {
    if (probe_out) {
        memset(probe_out, 0, sizeof(*probe_out));
    }

    int argc = 0;
    char **argv = NULL;
    if (!gtk_init_check(&argc, &argv)) {
        if (probe_out) {
            snprintf(probe_out->error, sizeof(probe_out->error), "gtk_init_check failed (check DISPLAY)");
        }
        return -1;
    }

    FpGuiApp app;
    memset(&app, 0, sizeof(app));
    app.cb = callbacks;
    app.user_data = user_data;
    app.auto_close_ms = auto_close_ms;
    app.probe_out = probe_out;
    app.t_start_ms = now_mono_ms();

    app.window = gtk_window_new(GTK_WINDOW_TOPLEVEL);
    gtk_window_set_title(GTK_WINDOW(app.window), app_title ? app_title : "FlowPilot Native Desktop");
    gtk_window_set_default_size(GTK_WINDOW(app.window), 1240, 780);
    g_signal_connect(app.window, "destroy", G_CALLBACK(gtk_main_quit), NULL);
    g_signal_connect(app.window, "map-event", G_CALLBACK(on_window_mapped), &app);

    GtkWidget *root = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
    gtk_container_set_border_width(GTK_CONTAINER(root), 8);
    gtk_container_add(GTK_CONTAINER(app.window), root);

    /* Status bar */
    GtkWidget *top = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 12);
    char banner[512];
    snprintf(banner, sizeof(banner), "%s | DataDir: %s", app_title ? app_title : "FlowPilot", data_dir ? data_dir : "~/.flowpilot");
    GtkWidget *title_lbl = gtk_label_new(banner);
    gtk_widget_set_halign(title_lbl, GTK_ALIGN_START);
    app.status_label = gtk_label_new("Initializing...");
    gtk_widget_set_halign(app.status_label, GTK_ALIGN_END);
    gtk_box_pack_start(GTK_BOX(top), title_lbl, TRUE, TRUE, 0);
    gtk_box_pack_end(GTK_BOX(top), app.status_label, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(root), top, FALSE, FALSE, 2);

    GtkWidget *notebook = gtk_notebook_new();
    gtk_box_pack_start(GTK_BOX(root), notebook, TRUE, TRUE, 0);

    /* Tab 1: Tasks */
    GtkWidget *tab_tasks = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
    GtkWidget *tbar = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    GtkWidget *btn_ref = gtk_button_new_with_label("Refresh Tasks");
    GtkWidget *btn_clr = gtk_button_new_with_label("Clear Tasks");
    g_signal_connect(btn_ref, "clicked", G_CALLBACK(on_refresh_clicked), &app);
    g_signal_connect(btn_clr, "clicked", G_CALLBACK(on_clear_tasks_clicked), &app);
    gtk_box_pack_start(GTK_BOX(tbar), btn_ref, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(tbar), btn_clr, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(tab_tasks), tbar, FALSE, FALSE, 0);

    app.tasks_store = gtk_list_store_new(8, G_TYPE_STRING, G_TYPE_STRING, G_TYPE_STRING,
                                         G_TYPE_STRING, G_TYPE_STRING, G_TYPE_STRING,
                                         G_TYPE_STRING, G_TYPE_STRING);
    const char *tcols[] = {"ID", "Name", "URL", "Status", "Priority", "Assigned Proxy", "Chrome PID", "Error"};
    GtkWidget *tscroll = gtk_scrolled_window_new(NULL, NULL);
    gtk_container_add(GTK_CONTAINER(tscroll), make_col_tree(app.tasks_store, tcols, 8));
    gtk_box_pack_start(GTK_BOX(tab_tasks), tscroll, TRUE, TRUE, 0);
    gtk_notebook_append_page(GTK_NOTEBOOK(notebook), tab_tasks, gtk_label_new("Tasks"));

    /* Tab 2: Parallel Batch */
    GtkWidget *tab_batch = gtk_grid_new();
    gtk_grid_set_row_spacing(GTK_GRID(tab_batch), 8);
    gtk_grid_set_column_spacing(GTK_GRID(tab_batch), 12);
    gtk_container_set_border_width(GTK_CONTAINER(tab_batch), 12);

    app.entry_batch_name = gtk_entry_new();
    gtk_entry_set_text(GTK_ENTRY(app.entry_batch_name), "parallel-chrome-batch");
    app.spin_batch_count = gtk_spin_button_new_with_range(1, 200, 1);
    gtk_spin_button_set_value(GTK_SPIN_BUTTON(app.spin_batch_count), 20);
    app.entry_url_base = gtk_entry_new();
    gtk_entry_set_text(GTK_ENTRY(app.entry_url_base), "http://127.0.0.1:8080/task-");
    app.chk_unique_proxy = gtk_check_button_new_with_label("Unique Healthy Proxy Per Chrome Process");
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(app.chk_unique_proxy), TRUE);
    app.chk_isolated = gtk_check_button_new_with_label("Isolated Chrome OS Process Per Task");
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(app.chk_isolated), TRUE);
    app.spin_launch_slots = gtk_spin_button_new_with_range(1, 64, 1);
    gtk_spin_button_set_value(GTK_SPIN_BUTTON(app.spin_launch_slots), 8);
    app.chk_headless = gtk_check_button_new_with_label("Use --headless=new (unchecked = visible DISPLAY window)");
    GtkWidget *btn_launch = gtk_button_new_with_label("Launch Parallel Chrome Batch");
    g_signal_connect(btn_launch, "clicked", G_CALLBACK(on_launch_batch_clicked), &app);

    gtk_grid_attach(GTK_GRID(tab_batch), gtk_label_new("Batch Name:"), 0, 0, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), app.entry_batch_name, 1, 0, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), gtk_label_new("Task Count:"), 0, 1, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), app.spin_batch_count, 1, 1, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), gtk_label_new("URL Prefix:"), 0, 2, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), app.entry_url_base, 1, 2, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), gtk_label_new("Chrome Launch Slots:"), 0, 3, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), app.spin_launch_slots, 1, 3, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), app.chk_unique_proxy, 0, 4, 2, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), app.chk_isolated, 0, 5, 2, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), app.chk_headless, 0, 6, 2, 1);
    gtk_grid_attach(GTK_GRID(tab_batch), btn_launch, 0, 7, 2, 1);
    gtk_notebook_append_page(GTK_NOTEBOOK(notebook), tab_batch, gtk_label_new("Parallel Batch"));

    /* Tab 3: Proxies */
    GtkWidget *tab_proxies = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
    GtkWidget *pbar = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    GtkWidget *btn_pimp = gtk_button_new_with_label("Import Proxies");
    GtkWidget *btn_pchk = gtk_button_new_with_label("Health Check All");
    g_signal_connect(btn_pimp, "clicked", G_CALLBACK(on_import_proxies_clicked), &app);
    g_signal_connect(btn_pchk, "clicked", G_CALLBACK(on_check_proxies_clicked), &app);
    gtk_box_pack_start(GTK_BOX(pbar), btn_pimp, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(pbar), btn_pchk, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(tab_proxies), pbar, FALSE, FALSE, 0);

    app.proxies_store = gtk_list_store_new(7, G_TYPE_STRING, G_TYPE_STRING, G_TYPE_STRING,
                                           G_TYPE_STRING, G_TYPE_STRING, G_TYPE_STRING, G_TYPE_STRING);
    const char *pcols[] = {"ID", "Server", "Protocol", "Auth (Masked)", "Geo", "Status", "Total Used"};
    GtkWidget *pscroll = gtk_scrolled_window_new(NULL, NULL);
    gtk_container_add(GTK_CONTAINER(pscroll), make_col_tree(app.proxies_store, pcols, 7));
    gtk_box_pack_start(GTK_BOX(tab_proxies), pscroll, TRUE, TRUE, 0);
    gtk_notebook_append_page(GTK_NOTEBOOK(notebook), tab_proxies, gtk_label_new("Proxies"));

    /* Tab 4: Runtime Config */
    GtkWidget *tab_cfg = gtk_grid_new();
    gtk_grid_set_row_spacing(GTK_GRID(tab_cfg), 8);
    gtk_grid_set_column_spacing(GTK_GRID(tab_cfg), 12);
    gtk_container_set_border_width(GTK_CONTAINER(tab_cfg), 12);

    FpGuiConfig cfg = {200, 8, 1, 1, 0, 1, 1};
    if (callbacks && callbacks->get_config) {
        callbacks->get_config(user_data, &cfg);
    }
    app.spin_cfg_qconc = gtk_spin_button_new_with_range(1, 512, 1);
    gtk_spin_button_set_value(GTK_SPIN_BUTTON(app.spin_cfg_qconc), cfg.queue_concurrency);
    app.spin_cfg_slots = gtk_spin_button_new_with_range(1, 64, 1);
    gtk_spin_button_set_value(GTK_SPIN_BUTTON(app.spin_cfg_slots), cfg.chrome_launch_slots);
    app.chk_cfg_proc = gtk_check_button_new_with_label("Isolated Browser Process Per Task");
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(app.chk_cfg_proc), cfg.process_per_task);
    app.chk_cfg_uniq = gtk_check_button_new_with_label("Unique Proxy Per Browser Process");
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(app.chk_cfg_uniq), cfg.unique_proxy_per_process);
    app.chk_cfg_headless = gtk_check_button_new_with_label("Prefer Headless Mode");
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(app.chk_cfg_headless), cfg.headless);
    app.chk_cfg_lean = gtk_check_button_new_with_label("Enable Lean Low-Memory Chrome Flags (V8 cap, zero background sync)");
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(app.chk_cfg_lean), cfg.lean_flags);
    app.chk_cfg_skip_seed = gtk_check_button_new_with_label("Skip Per-Task SQLite History Clone (Fast Profile Boot)");
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(app.chk_cfg_skip_seed), cfg.skip_history_seed);
    GtkWidget *btn_save_cfg = gtk_button_new_with_label("Save & Apply Performance Config");
    g_signal_connect(btn_save_cfg, "clicked", G_CALLBACK(on_save_cfg_clicked), &app);

    gtk_grid_attach(GTK_GRID(tab_cfg), gtk_label_new("Queue Concurrency:"), 0, 0, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_cfg), app.spin_cfg_qconc, 1, 0, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_cfg), gtk_label_new("Chrome Launch Parallel Slots:"), 0, 1, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_cfg), app.spin_cfg_slots, 1, 1, 1, 1);
    gtk_grid_attach(GTK_GRID(tab_cfg), app.chk_cfg_proc, 0, 2, 2, 1);
    gtk_grid_attach(GTK_GRID(tab_cfg), app.chk_cfg_uniq, 0, 3, 2, 1);
    gtk_grid_attach(GTK_GRID(tab_cfg), app.chk_cfg_headless, 0, 4, 2, 1);
    gtk_grid_attach(GTK_GRID(tab_cfg), app.chk_cfg_lean, 0, 5, 2, 1);
    gtk_grid_attach(GTK_GRID(tab_cfg), app.chk_cfg_skip_seed, 0, 6, 2, 1);
    gtk_grid_attach(GTK_GRID(tab_cfg), btn_save_cfg, 0, 7, 2, 1);
    gtk_notebook_append_page(GTK_NOTEBOOK(notebook), tab_cfg, gtk_label_new("Performance Config"));

    /* Tab 5: Observability & Self-Benchmark */
    GtkWidget *tab_obs = gtk_box_new(GTK_ORIENTATION_VERTICAL, 8);
    gtk_container_set_border_width(GTK_CONTAINER(tab_obs), 10);
    app.lbl_metrics_detail = gtk_label_new("Live metrics pending...");
    gtk_label_set_line_wrap(GTK_LABEL(app.lbl_metrics_detail), TRUE);
    gtk_box_pack_start(GTK_BOX(tab_obs), app.lbl_metrics_detail, FALSE, FALSE, 0);
    GtkWidget *btn_ubench = gtk_button_new_with_label("Run 1000-Task Queue & Unique-Proxy Microbenchmark");
    g_signal_connect(btn_ubench, "clicked", G_CALLBACK(on_run_microbench_clicked), &app);
    gtk_box_pack_start(GTK_BOX(tab_obs), btn_ubench, FALSE, FALSE, 0);
    GtkWidget *tv_bench = gtk_text_view_new();
    gtk_text_view_set_editable(GTK_TEXT_VIEW(tv_bench), FALSE);
    gtk_text_view_set_monospace(GTK_TEXT_VIEW(tv_bench), TRUE);
    app.bench_output_buf = gtk_text_view_get_buffer(GTK_TEXT_VIEW(tv_bench));
    gtk_box_pack_start(GTK_BOX(tab_obs), tv_bench, TRUE, TRUE, 0);
    gtk_notebook_append_page(GTK_NOTEBOOK(notebook), tab_obs, gtk_label_new("Observability"));

    gtk_widget_show_all(app.window);
    refresh_metrics(&app);
    refresh_tasks_store(&app);
    refresh_proxies_store(&app);

    guint tick_id = g_timeout_add(400, on_tick_refresh, &app);
    if (auto_close_ms > 0) {
        g_timeout_add((guint)auto_close_ms, on_probe_timeout, &app);
    }

    gtk_main();
    g_source_remove(tick_id);
    return 0;
}
