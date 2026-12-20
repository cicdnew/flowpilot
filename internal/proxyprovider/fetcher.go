package proxyprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"flowpilot/internal/models"
)

const (
	fetchTimeout      = 25 * time.Second
	maxFetchBodyBytes = 10 * 1024 * 1024
	maxAPIPages       = 10
)

// FetchProviderProxies calls a provider REST/list API and returns normalized proxies.
func FetchProviderProxies(ctx context.Context, cfg models.ProxyProviderConfig, preset *ProviderPreset) ([]ParsedProxy, int, error) {
	rawURL := strings.TrimSpace(cfg.APIURL)
	if rawURL == "" && preset != nil {
		rawURL = preset.APIEndpoint
	}
	if rawURL == "" {
		return nil, 0, fmt.Errorf("provider API URL is required")
	}

	authType := AuthType(strings.TrimSpace(cfg.AuthType))
	if authType == "" && preset != nil {
		authType = preset.AuthType
	}
	headerName := strings.TrimSpace(cfg.AuthHeaderName)
	if headerName == "" && preset != nil {
		headerName = preset.AuthHeaderName
	}
	queryParam := strings.TrimSpace(cfg.AuthQueryParam)
	if queryParam == "" && preset != nil {
		queryParam = preset.AuthQueryParam
	}
	method := strings.ToUpper(strings.TrimSpace(cfg.HTTPMethod))
	if method == "" && preset != nil {
		method = strings.ToUpper(strings.TrimSpace(preset.HTTPMethod))
	}
	if method == "" {
		method = http.MethodGet
	}
	format := ResponseFormat(strings.TrimSpace(cfg.ResponseFormat))
	if format == "" && preset != nil {
		format = preset.ResponseFormat
	}
	if format == "" {
		format = FormatAuto
	}

	if strings.Contains(rawURL, "{api_key}") {
		if strings.TrimSpace(cfg.APIKey) == "" {
			return nil, 0, fmt.Errorf("API key is required for this provider")
		}
		rawURL = strings.ReplaceAll(rawURL, "{api_key}", url.PathEscape(strings.TrimSpace(cfg.APIKey)))
	}
	if strings.Contains(rawURL, "{country}") {
		rawURL = strings.ReplaceAll(rawURL, "{country}", url.QueryEscape(strings.ToLower(strings.TrimSpace(cfg.Country))))
	}

	parsedURL, err := url.Parse(rawURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return nil, 0, fmt.Errorf("invalid provider API URL (must be http or https)")
	}

	if authType == AuthQueryParam && queryParam != "" && strings.TrimSpace(cfg.APIKey) != "" {
		q := parsedURL.Query()
		q.Set(queryParam, strings.TrimSpace(cfg.APIKey))
		parsedURL.RawQuery = q.Encode()
	}

	if authType != AuthNone && authType != AuthUserPass {
		if strings.TrimSpace(cfg.APIKey) == "" && strings.TrimSpace(cfg.Username) == "" && (preset == nil || !preset.OneClickZeroKey) {
			if authType == AuthBearer || authType == AuthToken || authType == AuthHeader || authType == AuthQueryParam || authType == AuthPathParam {
				return nil, 0, fmt.Errorf("API key is required for %s", cfg.Name)
			}
		}
	}

	client := &http.Client{Timeout: fetchTimeout}
	nextURL := parsedURL.String()
	var all []ParsedProxy
	totalSkipped := 0

	for page := 0; page < maxAPIPages && nextURL != "" && len(all) < maxParsedProxies; page++ {
		var bodyReader io.Reader
		if method == http.MethodPost && strings.TrimSpace(cfg.RequestBody) != "" {
			bodyReader = bytes.NewBufferString(cfg.RequestBody)
		}
		req, reqErr := http.NewRequestWithContext(ctx, method, nextURL, bodyReader)
		if reqErr != nil {
			return nil, totalSkipped, fmt.Errorf("build provider request: %w", reqErr)
		}
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("User-Agent", "FlowPilot-ProxySync/1.0")
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		applyAuth(req, authType, headerName, cfg)

		resp, doErr := client.Do(req)
		if doErr != nil {
			return nil, totalSkipped, fmt.Errorf("request provider API: %w", doErr)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxFetchBodyBytes))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, totalSkipped, fmt.Errorf("read provider response: %w", readErr)
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, totalSkipped, fmt.Errorf("authentication failed (HTTP %d) — verify your API key", resp.StatusCode)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, totalSkipped, fmt.Errorf("provider API returned HTTP %d: %s", resp.StatusCode, snippet(body))
		}

		items, skipped, parseErr := ParseProxies(body, format, cfg.Protocol, cfg.Username, cfg.Password, cfg.Country)
		if parseErr != nil {
			return nil, totalSkipped, parseErr
		}
		all = append(all, items...)
		totalSkipped += skipped

		// Follow Webshare/paginated DRF "next" cursor only for GET.
		if method == http.MethodGet {
			nextURL = extractNextPageURL(body, nextURL)
		} else {
			nextURL = ""
		}
	}

	if len(all) > maxParsedProxies {
		all = all[:maxParsedProxies]
	}
	return all, totalSkipped, nil
}

func applyAuth(req *http.Request, authType AuthType, headerName string, cfg models.ProxyProviderConfig) {
	key := strings.TrimSpace(cfg.APIKey)
	switch authType {
	case AuthBearer:
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	case AuthToken:
		if key != "" {
			req.Header.Set("Authorization", "Token "+key)
		}
	case AuthHeader:
		if key != "" && headerName != "" {
			req.Header.Set(headerName, key)
		}
	case AuthBasic:
		if cfg.Username != "" || cfg.Password != "" {
			req.SetBasicAuth(cfg.Username, cfg.Password)
		} else if key != "" {
			req.SetBasicAuth(key, "")
		}
	}
}

func extractNextPageURL(body []byte, currentURL string) string {
	trimmed := bytes.TrimSpace(body)
	if !bytes.HasPrefix(trimmed, []byte("{")) {
		return ""
	}
	var obj struct {
		Next *string `json:"next"`
	}
	if json.Unmarshal(trimmed, &obj) != nil || obj.Next == nil {
		return ""
	}
	next := strings.TrimSpace(*obj.Next)
	if next == "" || next == currentURL {
		return ""
	}
	u, err := url.Parse(next)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return next
}

func snippet(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > 160 {
		return s[:160] + "..."
	}
	return s
}
