package database

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"time"

	"flowpilot/internal/crypto"
	"flowpilot/internal/models"
)

const proxySelectCols = `id, server, protocol, username, password, geo, city, proxy_type, provider_id, provider_name, exit_ip, status, latency, success_rate, total_used, max_requests_per_minute, last_checked, created_at`

// ProxyHealthUpdate holds one batched health-check result for bulk persistence.
type ProxyHealthUpdate struct {
	ID      string
	Status  models.ProxyStatus
	Latency int
	ExitIP  string
}

func (db *DB) scanProxyRow(rows *sql.Rows) (*models.Proxy, error) {
	var p models.Proxy
	var lastChecked sql.NullTime

	err := rows.Scan(
		&p.ID, &p.Server, &p.Protocol, &p.Username, &p.Password,
		&p.Geo, &p.City, &p.ProxyType, &p.ProviderID, &p.ProviderName, &p.ExitIP,
		&p.Status, &p.Latency, &p.SuccessRate, &p.TotalUsed, &p.MaxRequestsPerMinute,
		&lastChecked, &p.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	if lastChecked.Valid {
		p.LastChecked = &lastChecked.Time
	}

	if p.Username != "" {
		decUser, err := crypto.Decrypt(p.Username)
		if err != nil {
			return nil, fmt.Errorf("decrypt proxy username for %s: %w", p.ID, err)
		}
		p.Username = decUser
	}
	if p.Password != "" {
		decPass, err := crypto.Decrypt(p.Password)
		if err != nil {
			return nil, fmt.Errorf("decrypt proxy password for %s: %w", p.ID, err)
		}
		p.Password = decPass
	}

	return &p, nil
}

func (db *DB) CreateProxy(ctx context.Context, proxy models.Proxy) error {
	encUsername, err := crypto.Encrypt(proxy.Username)
	if err != nil {
		return fmt.Errorf("encrypt proxy username: %w", err)
	}
	encPassword, err := crypto.Encrypt(proxy.Password)
	if err != nil {
		return fmt.Errorf("encrypt proxy password: %w", err)
	}

	_, err = db.conn.ExecContext(ctx, `
		INSERT INTO proxies (id, server, protocol, username, password, geo, city, proxy_type, provider_id, provider_name, exit_ip, status, max_requests_per_minute, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		proxy.ID, proxy.Server, proxy.Protocol, encUsername, encPassword,
		proxy.Geo, proxy.City, proxy.ProxyType, proxy.ProviderID, proxy.ProviderName, proxy.ExitIP,
		proxy.Status, proxy.MaxRequestsPerMinute, proxy.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert proxy %s: %w", proxy.ID, err)
	}
	db.bumpProxyVersion()
	return nil
}

// BulkCreateProxies inserts multiple proxies in a single SQLite transaction.
func (db *DB) BulkCreateProxies(ctx context.Context, proxies []models.Proxy) error {
	if len(proxies) == 0 {
		return nil
	}
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin bulk proxy insert: %w", err)
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO proxies (id, server, protocol, username, password, geo, city, proxy_type, provider_id, provider_name, exit_ip, status, latency, max_requests_per_minute, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("prepare bulk proxy insert: %w", err)
	}
	defer stmt.Close()

	for _, proxy := range proxies {
		encUser, err := crypto.Encrypt(proxy.Username)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("encrypt proxy username: %w", err)
		}
		encPass, err := crypto.Encrypt(proxy.Password)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("encrypt proxy password: %w", err)
		}
		status := proxy.Status
		if status == "" {
			status = models.ProxyStatusUnknown
		}
		if _, err := stmt.ExecContext(ctx,
			proxy.ID, proxy.Server, proxy.Protocol, encUser, encPass,
			proxy.Geo, proxy.City, proxy.ProxyType, proxy.ProviderID, proxy.ProviderName, proxy.ExitIP,
			status, proxy.Latency, proxy.MaxRequestsPerMinute, proxy.CreatedAt,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("bulk insert proxy %s: %w", proxy.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit bulk proxy insert: %w", err)
	}
	db.bumpProxyVersion()
	return nil
}

// ReplaceProviderProxies atomically replaces all proxies owned by providerID.
func (db *DB) ReplaceProviderProxies(ctx context.Context, providerID string, proxies []models.Proxy) (added int, updated int, err error) {
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("begin replace provider proxies: %w", err)
	}

	existing := make(map[string]string)
	rows, err := tx.QueryContext(ctx, `SELECT id, server || '|' || protocol || '|' || geo FROM proxies WHERE provider_id = ?`, providerID)
	if err != nil {
		_ = tx.Rollback()
		return 0, 0, fmt.Errorf("query existing provider proxies: %w", err)
	}
	for rows.Next() {
		var id, key string
		if scanErr := rows.Scan(&id, &key); scanErr == nil {
			existing[key] = id
		}
	}
	_ = rows.Close()

	keep := make(map[string]struct{}, len(proxies))
	insertStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO proxies (id, server, protocol, username, password, geo, city, proxy_type, provider_id, provider_name, exit_ip, status, latency, max_requests_per_minute, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return 0, 0, fmt.Errorf("prepare provider proxy insert: %w", err)
	}
	defer insertStmt.Close()

	updateStmt, err := tx.PrepareContext(ctx, `
		UPDATE proxies SET username = ?, password = ?, city = ?, proxy_type = ?, provider_name = ?, max_requests_per_minute = ?
		WHERE id = ?`)
	if err != nil {
		_ = tx.Rollback()
		return 0, 0, fmt.Errorf("prepare provider proxy update: %w", err)
	}
	defer updateStmt.Close()

	for _, proxy := range proxies {
		encUser, encErr := crypto.Encrypt(proxy.Username)
		if encErr != nil {
			_ = tx.Rollback()
			return 0, 0, fmt.Errorf("encrypt proxy username: %w", encErr)
		}
		encPass, encErr := crypto.Encrypt(proxy.Password)
		if encErr != nil {
			_ = tx.Rollback()
			return 0, 0, fmt.Errorf("encrypt proxy password: %w", encErr)
		}
		key := proxy.Server + "|" + string(proxy.Protocol) + "|" + proxy.Geo
		if existingID, ok := existing[key]; ok {
			if _, execErr := updateStmt.ExecContext(ctx,
				encUser, encPass, proxy.City, proxy.ProxyType, proxy.ProviderName, proxy.MaxRequestsPerMinute, existingID,
			); execErr != nil {
				_ = tx.Rollback()
				return 0, 0, fmt.Errorf("update provider proxy %s: %w", existingID, execErr)
			}
			keep[existingID] = struct{}{}
			updated++
			continue
		}
		status := proxy.Status
		if status == "" {
			status = models.ProxyStatusUnknown
		}
		if _, execErr := insertStmt.ExecContext(ctx,
			proxy.ID, proxy.Server, proxy.Protocol, encUser, encPass,
			proxy.Geo, proxy.City, proxy.ProxyType, providerID, proxy.ProviderName, proxy.ExitIP,
			status, proxy.Latency, proxy.MaxRequestsPerMinute, proxy.CreatedAt,
		); execErr != nil {
			_ = tx.Rollback()
			return 0, 0, fmt.Errorf("insert provider proxy %s: %w", proxy.ID, execErr)
		}
		keep[proxy.ID] = struct{}{}
		added++
	}

	for _, oldID := range existing {
		if _, stillPresent := keep[oldID]; stillPresent {
			continue
		}
		if _, delErr := tx.ExecContext(ctx, `DELETE FROM proxies WHERE id = ?`, oldID); delErr != nil {
			_ = tx.Rollback()
			return 0, 0, fmt.Errorf("prune stale provider proxy %s: %w", oldID, delErr)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("commit replace provider proxies: %w", err)
	}
	db.bumpProxyVersion()
	return added, updated, nil
}

// DeleteProxiesByProvider deletes all proxies owned by providerID and returns the deleted count.
func (db *DB) DeleteProxiesByProvider(ctx context.Context, providerID string) (int64, error) {
	res, err := db.conn.ExecContext(ctx, `DELETE FROM proxies WHERE provider_id = ?`, providerID)
	if err != nil {
		return 0, fmt.Errorf("delete proxies for provider %s: %w", providerID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("check deleted proxies for provider %s: %w", providerID, err)
	}
	if n > 0 {
		db.bumpProxyVersion()
	}
	return n, nil
}

// CountProxiesByProvider returns total and healthy counts per provider_id.
func (db *DB) CountProxiesByProvider(ctx context.Context) (map[string][2]int, error) {
	rows, err := db.readConn.QueryContext(ctx, `
		SELECT provider_id, COUNT(1), SUM(CASE WHEN status = 'healthy' THEN 1 ELSE 0 END)
		FROM proxies WHERE provider_id != '' GROUP BY provider_id`)
	if err != nil {
		return nil, fmt.Errorf("count proxies by provider: %w", err)
	}
	defer rows.Close()
	out := make(map[string][2]int)
	for rows.Next() {
		var pid string
		var total, healthy int
		if err := rows.Scan(&pid, &total, &healthy); err != nil {
			return nil, fmt.Errorf("scan provider proxy counts: %w", err)
		}
		out[pid] = [2]int{total, healthy}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate provider proxy counts: %w", err)
	}
	return out, nil
}

func (db *DB) ListProxies(ctx context.Context) ([]models.Proxy, error) {
	rows, err := db.readConn.QueryContext(ctx, `SELECT `+proxySelectCols+`
		FROM proxies ORDER BY success_rate DESC, latency ASC`)
	if err != nil {
		return nil, fmt.Errorf("query proxies: %w", err)
	}
	defer rows.Close()

	var proxies []models.Proxy
	for rows.Next() {
		p, err := db.scanProxyRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan proxy row: %w", err)
		}
		proxies = append(proxies, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf(errIterateProxies, err)
	}
	return proxies, nil
}

func (db *DB) ListProxiesBestEffort(ctx context.Context) ([]models.Proxy, int, error) {
	rows, err := db.readConn.QueryContext(ctx, `SELECT `+proxySelectCols+`
		FROM proxies ORDER BY success_rate DESC, latency ASC`)
	if err != nil {
		return nil, 0, fmt.Errorf("query proxies: %w", err)
	}
	defer rows.Close()

	var proxies []models.Proxy
	skipped := 0
	for rows.Next() {
		p, err := db.scanProxyRow(rows)
		if err != nil {
			skipped++
			log.Printf("skip invalid proxy row: %v", err)
			continue
		}
		proxies = append(proxies, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, skipped, fmt.Errorf(errIterateProxies, err)
	}
	return proxies, skipped, nil
}

func (db *DB) ListHealthyProxies(ctx context.Context) ([]models.Proxy, error) {
	rows, err := db.readConn.QueryContext(ctx, `SELECT `+proxySelectCols+`
		FROM proxies WHERE status = 'healthy' ORDER BY success_rate DESC, latency ASC`)
	if err != nil {
		return nil, fmt.Errorf("query healthy proxies: %w", err)
	}
	defer rows.Close()

	var proxies []models.Proxy
	for rows.Next() {
		p, err := db.scanProxyRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan proxy row: %w", err)
		}
		proxies = append(proxies, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf(errIterateProxies, err)
	}
	return proxies, nil
}

func (db *DB) UpdateProxyHealth(ctx context.Context, id string, status models.ProxyStatus, latency int) error {
	now := time.Now()
	res, err := db.conn.ExecContext(ctx, `UPDATE proxies SET status = ?, latency = ?, last_checked = ? WHERE id = ?`,
		status, latency, now, id)
	if err != nil {
		return fmt.Errorf("update proxy %s health: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check health update for proxy %s: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("proxy %s not found", id)
	}
	db.bumpProxyVersion()
	return nil
}

// UpdateProxyHealthWithIP updates health, latency, and optional exit IP.
func (db *DB) UpdateProxyHealthWithIP(ctx context.Context, id string, status models.ProxyStatus, latency int, exitIP string) error {
	now := time.Now()
	var res sql.Result
	var err error
	if exitIP != "" {
		res, err = db.conn.ExecContext(ctx, `UPDATE proxies SET status = ?, latency = ?, exit_ip = ?, last_checked = ? WHERE id = ?`,
			status, latency, exitIP, now, id)
	} else {
		res, err = db.conn.ExecContext(ctx, `UPDATE proxies SET status = ?, latency = ?, last_checked = ? WHERE id = ?`,
			status, latency, now, id)
	}
	if err != nil {
		return fmt.Errorf("update proxy %s health: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check health update for proxy %s: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("proxy %s not found", id)
	}
	db.bumpProxyVersion()
	return nil
}

// UpdateProxyHealthBatch persists many health-check results in a single transaction.
func (db *DB) UpdateProxyHealthBatch(ctx context.Context, updates []ProxyHealthUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin batch proxy health update: %w", err)
	}
	stmtNoIP, err := tx.PrepareContext(ctx, `UPDATE proxies SET status = ?, latency = ?, last_checked = ? WHERE id = ?`)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("prepare batch health update: %w", err)
	}
	defer stmtNoIP.Close()

	stmtWithIP, err := tx.PrepareContext(ctx, `UPDATE proxies SET status = ?, latency = ?, exit_ip = ?, last_checked = ? WHERE id = ?`)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("prepare batch health update with ip: %w", err)
	}
	defer stmtWithIP.Close()

	now := time.Now()
	for _, u := range updates {
		if u.ExitIP != "" {
			if _, err := stmtWithIP.ExecContext(ctx, u.Status, u.Latency, u.ExitIP, now, u.ID); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("batch update proxy %s health: %w", u.ID, err)
			}
		} else {
			if _, err := stmtNoIP.ExecContext(ctx, u.Status, u.Latency, now, u.ID); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("batch update proxy %s health: %w", u.ID, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit batch proxy health update: %w", err)
	}
	db.bumpProxyVersion()
	return nil
}

func (db *DB) IncrementProxyUsage(ctx context.Context, id string, success bool) error {
	var err error
	if success {
		_, err = db.conn.ExecContext(ctx, `UPDATE proxies SET total_used = total_used + 1,
			success_rate = (success_rate * total_used + 1.0) / (total_used + 1) WHERE id = ?`, id)
	} else {
		_, err = db.conn.ExecContext(ctx, `UPDATE proxies SET total_used = total_used + 1,
			success_rate = (success_rate * total_used) / (total_used + 1) WHERE id = ?`, id)
	}
	if err != nil {
		return fmt.Errorf("increment proxy %s usage: %w", id, err)
	}
	db.bumpProxyVersion()
	return nil
}

func (db *DB) DeleteProxy(ctx context.Context, id string) error {
	res, err := db.conn.ExecContext(ctx, `DELETE FROM proxies WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete proxy %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check delete result for proxy %s: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("proxy %s not found", id)
	}
	db.bumpProxyVersion()
	return nil
}
