package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"flowpilot/internal/crypto"
	"flowpilot/internal/models"
)

const proxyProviderCols = `id, preset_id, name, category, setup_mode, enabled, auth_type, auth_header_name, auth_query_param, api_url, api_key, username, password, gateway_host, gateway_port, protocol, proxy_type, country, city, session_count, session_ttl, response_format, http_method, request_body, auto_sync_minutes, custom_template, last_sync_at, last_sync_count, last_error, created_at, updated_at`

func scanProxyProvider(scan func(dest ...any) error) (*models.ProxyProviderConfig, error) {
	var p models.ProxyProviderConfig
	var enabled int
	var lastSync sql.NullTime
	err := scan(
		&p.ID, &p.PresetID, &p.Name, &p.Category, &p.SetupMode, &enabled,
		&p.AuthType, &p.AuthHeaderName, &p.AuthQueryParam, &p.APIURL,
		&p.APIKey, &p.Username, &p.Password, &p.GatewayHost, &p.GatewayPort,
		&p.Protocol, &p.ProxyType, &p.Country, &p.City, &p.SessionCount, &p.SessionTTL,
		&p.ResponseFormat, &p.HTTPMethod, &p.RequestBody, &p.AutoSyncMinutes, &p.CustomTemplate,
		&lastSync, &p.LastSyncCount, &p.LastError, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	p.Enabled = enabled != 0
	if lastSync.Valid {
		p.LastSyncAt = &lastSync.Time
	}
	if p.APIKey != "" {
		dec, err := crypto.Decrypt(p.APIKey)
		if err != nil {
			return nil, fmt.Errorf("decrypt provider api key for %s: %w", p.ID, err)
		}
		p.APIKey = dec
	}
	if p.Username != "" {
		dec, err := crypto.Decrypt(p.Username)
		if err != nil {
			return nil, fmt.Errorf("decrypt provider username for %s: %w", p.ID, err)
		}
		p.Username = dec
	}
	if p.Password != "" {
		dec, err := crypto.Decrypt(p.Password)
		if err != nil {
			return nil, fmt.Errorf("decrypt provider password for %s: %w", p.ID, err)
		}
		p.Password = dec
	}
	return &p, nil
}

func (db *DB) CreateProxyProvider(ctx context.Context, p models.ProxyProviderConfig) error {
	encKey, err := crypto.Encrypt(p.APIKey)
	if err != nil {
		return fmt.Errorf("encrypt provider api key: %w", err)
	}
	encUser, err := crypto.Encrypt(p.Username)
	if err != nil {
		return fmt.Errorf("encrypt provider username: %w", err)
	}
	encPass, err := crypto.Encrypt(p.Password)
	if err != nil {
		return fmt.Errorf("encrypt provider password: %w", err)
	}
	_, err = db.conn.ExecContext(ctx, `
		INSERT INTO proxy_providers (`+proxyProviderCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.PresetID, p.Name, p.Category, p.SetupMode, boolToInt(p.Enabled),
		p.AuthType, p.AuthHeaderName, p.AuthQueryParam, p.APIURL,
		encKey, encUser, encPass, p.GatewayHost, p.GatewayPort,
		p.Protocol, p.ProxyType, p.Country, p.City, p.SessionCount, p.SessionTTL,
		p.ResponseFormat, p.HTTPMethod, p.RequestBody, p.AutoSyncMinutes, p.CustomTemplate,
		p.LastSyncAt, p.LastSyncCount, p.LastError, p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert proxy provider %s: %w", p.ID, err)
	}
	return nil
}

func (db *DB) UpdateProxyProvider(ctx context.Context, p models.ProxyProviderConfig) error {
	encKey, err := crypto.Encrypt(p.APIKey)
	if err != nil {
		return fmt.Errorf("encrypt provider api key: %w", err)
	}
	encUser, err := crypto.Encrypt(p.Username)
	if err != nil {
		return fmt.Errorf("encrypt provider username: %w", err)
	}
	encPass, err := crypto.Encrypt(p.Password)
	if err != nil {
		return fmt.Errorf("encrypt provider password: %w", err)
	}
	res, err := db.conn.ExecContext(ctx, `
		UPDATE proxy_providers SET
			preset_id = ?, name = ?, category = ?, setup_mode = ?, enabled = ?,
			auth_type = ?, auth_header_name = ?, auth_query_param = ?, api_url = ?,
			api_key = ?, username = ?, password = ?, gateway_host = ?, gateway_port = ?,
			protocol = ?, proxy_type = ?, country = ?, city = ?, session_count = ?, session_ttl = ?,
			response_format = ?, http_method = ?, request_body = ?, auto_sync_minutes = ?,
			custom_template = ?, updated_at = ?
		WHERE id = ?`,
		p.PresetID, p.Name, p.Category, p.SetupMode, boolToInt(p.Enabled),
		p.AuthType, p.AuthHeaderName, p.AuthQueryParam, p.APIURL,
		encKey, encUser, encPass, p.GatewayHost, p.GatewayPort,
		p.Protocol, p.ProxyType, p.Country, p.City, p.SessionCount, p.SessionTTL,
		p.ResponseFormat, p.HTTPMethod, p.RequestBody, p.AutoSyncMinutes,
		p.CustomTemplate, time.Now(), p.ID,
	)
	if err != nil {
		return fmt.Errorf("update proxy provider %s: %w", p.ID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check update result for proxy provider %s: %w", p.ID, err)
	}
	if n == 0 {
		return fmt.Errorf("proxy provider %s not found", p.ID)
	}
	return nil
}

func (db *DB) UpdateProxyProviderSyncStatus(ctx context.Context, id string, count int, syncErr string) error {
	now := time.Now()
	_, err := db.conn.ExecContext(ctx, `
		UPDATE proxy_providers SET last_sync_at = ?, last_sync_count = ?, last_error = ?, updated_at = ?
		WHERE id = ?`,
		now, count, syncErr, now, id,
	)
	if err != nil {
		return fmt.Errorf("update proxy provider sync status %s: %w", id, err)
	}
	return nil
}

func (db *DB) SetProxyProviderEnabled(ctx context.Context, id string, enabled bool) error {
	res, err := db.conn.ExecContext(ctx, `UPDATE proxy_providers SET enabled = ?, updated_at = ? WHERE id = ?`,
		boolToInt(enabled), time.Now(), id)
	if err != nil {
		return fmt.Errorf("set proxy provider %s enabled: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check toggle result for proxy provider %s: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("proxy provider %s not found", id)
	}
	return nil
}

func (db *DB) GetProxyProvider(ctx context.Context, id string) (*models.ProxyProviderConfig, error) {
	row := db.readConn.QueryRowContext(ctx, `SELECT `+proxyProviderCols+` FROM proxy_providers WHERE id = ?`, id)
	p, err := scanProxyProvider(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("proxy provider %s not found", id)
	}
	if err != nil {
		return nil, fmt.Errorf("get proxy provider %s: %w", id, err)
	}
	return p, nil
}

func (db *DB) ListProxyProviders(ctx context.Context) ([]models.ProxyProviderConfig, error) {
	rows, err := db.readConn.QueryContext(ctx, `SELECT `+proxyProviderCols+` FROM proxy_providers ORDER BY enabled DESC, name ASC, created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("query proxy providers: %w", err)
	}
	defer rows.Close()

	var out []models.ProxyProviderConfig
	for rows.Next() {
		p, err := scanProxyProvider(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("scan proxy provider row: %w", err)
		}
		out = append(out, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate proxy providers: %w", err)
	}
	return out, nil
}

func (db *DB) DeleteProxyProvider(ctx context.Context, id string) error {
	res, err := db.conn.ExecContext(ctx, `DELETE FROM proxy_providers WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete proxy provider %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check delete result for proxy provider %s: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("proxy provider %s not found", id)
	}
	return nil
}
