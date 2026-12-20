package proxyprovider

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"flowpilot/internal/models"
)

const maxParsedProxies = 5000

// ParseProxies converts API payloads or pasted proxy lists into normalized proxies.
func ParseProxies(body []byte, format ResponseFormat, defaultProtocol, defaultUser, defaultPass, defaultGeo string) ([]ParsedProxy, int, error) {
	if defaultProtocol == "" {
		defaultProtocol = string(models.ProxyHTTP)
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil, 0, nil
	}

	switch format {
	case FormatJSONWebshare:
		return parseWebshareJSON(body, defaultProtocol, defaultUser, defaultPass, defaultGeo)
	case FormatJSONGeonode:
		return parseGeonodeJSON(body, defaultProtocol, defaultGeo)
	case FormatJSONProxyScrape:
		return parseProxyScrapeJSON(body, defaultProtocol, defaultGeo)
	case FormatJSONProxy6:
		return parseProxy6JSON(body, defaultProtocol, defaultGeo)
	case FormatJSONZones:
		return nil, 0, fmt.Errorf("zone-list API returns zone names rather than direct proxy endpoints; configure gateway mode with your zone credentials")
	case FormatJSONGeneric:
		return parseGenericJSON(body, defaultProtocol, defaultUser, defaultPass, defaultGeo)
	case FormatCSV:
		return parseCSV(trimmed, defaultProtocol, defaultUser, defaultPass, defaultGeo)
	case FormatPlainText:
		return parseLines(trimmed, defaultProtocol, defaultUser, defaultPass, defaultGeo)
	default:
		return parseAuto(body, trimmed, defaultProtocol, defaultUser, defaultPass, defaultGeo)
	}
}

func parseAuto(body []byte, trimmed, defaultProto, defaultUser, defaultPass, defaultGeo string) ([]ParsedProxy, int, error) {
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if items, skipped, err := parseGenericJSON(body, defaultProto, defaultUser, defaultPass, defaultGeo); err == nil && len(items) > 0 {
			return items, skipped, nil
		}
		if items, skipped, err := parseWebshareJSON(body, defaultProto, defaultUser, defaultPass, defaultGeo); err == nil && len(items) > 0 {
			return items, skipped, nil
		}
		if items, skipped, err := parseProxyScrapeJSON(body, defaultProto, defaultGeo); err == nil && len(items) > 0 {
			return items, skipped, nil
		}
		if items, skipped, err := parseGeonodeJSON(body, defaultProto, defaultGeo); err == nil && len(items) > 0 {
			return items, skipped, nil
		}
		if items, skipped, err := parseProxy6JSON(body, defaultProto, defaultGeo); err == nil && len(items) > 0 {
			return items, skipped, nil
		}
	}
	firstLine := strings.SplitN(trimmed, "\n", 2)[0]
	if strings.Contains(firstLine, ",") && !strings.Contains(firstLine, "://") {
		if items, skipped, err := parseCSV(trimmed, defaultProto, defaultUser, defaultPass, defaultGeo); err == nil && len(items) > 0 {
			return items, skipped, nil
		}
	}
	return parseLines(trimmed, defaultProto, defaultUser, defaultPass, defaultGeo)
}

func parseWebshareJSON(body []byte, defaultProto, defaultUser, defaultPass, defaultGeo string) ([]ParsedProxy, int, error) {
	var resp struct {
		Results []struct {
			ProxyAddress string `json:"proxy_address"`
			Port         int    `json:"port"`
			Username     string `json:"username"`
			Password     string `json:"password"`
			CountryCode  string `json:"country_code"`
			CityName     string `json:"city_name"`
			Valid        *bool  `json:"valid"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, 0, fmt.Errorf("parse webshare json: %w", err)
	}
	out := make([]ParsedProxy, 0, len(resp.Results))
	skipped := 0
	for _, r := range resp.Results {
		if len(out) >= maxParsedProxies {
			break
		}
		if (r.Valid != nil && !*r.Valid) || r.ProxyAddress == "" || r.Port <= 0 {
			skipped++
			continue
		}
		user := firstNonEmpty(r.Username, defaultUser)
		pass := firstNonEmpty(r.Password, defaultPass)
		geo := strings.ToUpper(firstNonEmpty(r.CountryCode, defaultGeo))
		out = append(out, ParsedProxy{
			Server:   net.JoinHostPort(strings.TrimSpace(r.ProxyAddress), strconv.Itoa(r.Port)),
			Protocol: normalizeProto(defaultProto),
			Username: user,
			Password: pass,
			Geo:      geo,
			City:     strings.TrimSpace(r.CityName),
		})
	}
	return out, skipped, nil
}

func parseGeonodeJSON(body []byte, defaultProto, defaultGeo string) ([]ParsedProxy, int, error) {
	var resp struct {
		Data []struct {
			IP           string   `json:"ip"`
			Port         any      `json:"port"`
			Protocols    []string `json:"protocols"`
			Country      string   `json:"country"`
			City         string   `json:"city"`
			Latency      float64  `json:"latency"`
			ResponseTime float64  `json:"responseTime"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, 0, fmt.Errorf("parse geonode json: %w", err)
	}
	out := make([]ParsedProxy, 0, len(resp.Data))
	skipped := 0
	for _, item := range resp.Data {
		if len(out) >= maxParsedProxies {
			break
		}
		port := anyToPort(item.Port)
		if item.IP == "" || port <= 0 {
			skipped++
			continue
		}
		proto := pickProtocol(item.Protocols, defaultProto)
		if proto == "" {
			skipped++
			continue
		}
		latency := int(item.Latency)
		if latency <= 0 && item.ResponseTime > 0 {
			latency = int(item.ResponseTime)
		}
		out = append(out, ParsedProxy{
			Server:    net.JoinHostPort(strings.TrimSpace(item.IP), strconv.Itoa(port)),
			Protocol:  normalizeProto(proto),
			Geo:       strings.ToUpper(firstNonEmpty(item.Country, defaultGeo)),
			City:      strings.TrimSpace(item.City),
			ProxyType: "free",
			Latency:   latency,
		})
	}
	return out, skipped, nil
}

func parseProxyScrapeJSON(body []byte, defaultProto, defaultGeo string) ([]ParsedProxy, int, error) {
	var resp struct {
		Proxies []struct {
			Proxy    string `json:"proxy"`
			Protocol string `json:"protocol"`
			IP       string `json:"ip"`
			Port     int    `json:"port"`
			Alive    *bool  `json:"alive"`
			Timeout  float64 `json:"timeout"`
			IPData   struct {
				CountryCode string `json:"countryCode"`
				City        string `json:"city"`
			} `json:"ip_data"`
		} `json:"proxies"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, 0, fmt.Errorf("parse proxyscrape json: %w", err)
	}
	out := make([]ParsedProxy, 0, len(resp.Proxies))
	skipped := 0
	for _, item := range resp.Proxies {
		if len(out) >= maxParsedProxies {
			break
		}
		if item.Alive != nil && !*item.Alive {
			skipped++
			continue
		}
		rawProto := strings.ToLower(strings.TrimSpace(item.Protocol))
		if rawProto == "socks4" {
			skipped++
			continue
		}
		server := ""
		if item.IP != "" && item.Port > 0 {
			server = net.JoinHostPort(item.IP, strconv.Itoa(item.Port))
		} else if item.Proxy != "" {
			if p, ok := ParseProxyLine(item.Proxy, defaultProto, "", "", defaultGeo); ok {
				p.Geo = strings.ToUpper(firstNonEmpty(item.IPData.CountryCode, p.Geo, defaultGeo))
				p.City = strings.TrimSpace(item.IPData.City)
				p.ProxyType = "free"
				out = append(out, p)
				continue
			}
		}
		if server == "" {
			skipped++
			continue
		}
		out = append(out, ParsedProxy{
			Server:    server,
			Protocol:  normalizeProto(firstNonEmpty(rawProto, defaultProto)),
			Geo:       strings.ToUpper(firstNonEmpty(item.IPData.CountryCode, defaultGeo)),
			City:      strings.TrimSpace(item.IPData.City),
			ProxyType: "free",
			Latency:   int(item.Timeout),
		})
	}
	return out, skipped, nil
}

func parseProxy6JSON(body []byte, defaultProto, defaultGeo string) ([]ParsedProxy, int, error) {
	var resp struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		List   map[string]struct {
			IP      string `json:"ip"`
			Host    string `json:"host"`
			Port    any    `json:"port"`
			User    string `json:"user"`
			Pass    string `json:"pass"`
			Type    string `json:"type"`
			Country string `json:"country"`
			Active  string `json:"active"`
		} `json:"list"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, 0, fmt.Errorf("parse proxy6 json: %w", err)
	}
	if resp.Status != "" && !strings.EqualFold(resp.Status, "yes") && len(resp.List) == 0 {
		return nil, 0, fmt.Errorf("proxy6 api error: %s", firstNonEmpty(resp.Error, resp.Status))
	}
	out := make([]ParsedProxy, 0, len(resp.List))
	skipped := 0
	for _, item := range resp.List {
		if len(out) >= maxParsedProxies {
			break
		}
		if item.Active != "" && item.Active != "1" {
			skipped++
			continue
		}
		host := firstNonEmpty(item.Host, item.IP)
		port := anyToPort(item.Port)
		if host == "" || port <= 0 {
			skipped++
			continue
		}
		proto := defaultProto
		if strings.EqualFold(item.Type, "socks") || strings.EqualFold(item.Type, "socks5") {
			proto = string(models.ProxySOCKS5)
		} else if strings.EqualFold(item.Type, "http") || strings.EqualFold(item.Type, "https") {
			proto = strings.ToLower(item.Type)
		}
		out = append(out, ParsedProxy{
			Server:   net.JoinHostPort(host, strconv.Itoa(port)),
			Protocol: normalizeProto(proto),
			Username: item.User,
			Password: item.Pass,
			Geo:      strings.ToUpper(firstNonEmpty(item.Country, defaultGeo)),
		})
	}
	return out, skipped, nil
}

func parseGenericJSON(body []byte, defaultProto, defaultUser, defaultPass, defaultGeo string) ([]ParsedProxy, int, error) {
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, 0, fmt.Errorf("parse json: %w", err)
	}
	var items []any
	switch v := raw.(type) {
	case []any:
		items = v
	case map[string]any:
		if arr := extractArrayFromMap(v); arr != nil {
			items = arr
		} else if p, ok := proxyFromMap(v, defaultProto, defaultUser, defaultPass, defaultGeo); ok {
			return []ParsedProxy{p}, 0, nil
		} else {
			return nil, 0, fmt.Errorf("no proxy list found in JSON object")
		}
	default:
		return nil, 0, fmt.Errorf("unexpected JSON payload")
	}

	out := make([]ParsedProxy, 0, len(items))
	skipped := 0
	for _, entry := range items {
		if len(out) >= maxParsedProxies {
			break
		}
		switch val := entry.(type) {
		case string:
			if p, ok := ParseProxyLine(val, defaultProto, defaultUser, defaultPass, defaultGeo); ok {
				out = append(out, p)
			} else {
				skipped++
			}
		case map[string]any:
			if p, ok := proxyFromMap(val, defaultProto, defaultUser, defaultPass, defaultGeo); ok {
				out = append(out, p)
			} else {
				skipped++
			}
		default:
			skipped++
		}
	}
	return out, skipped, nil
}

func extractArrayFromMap(m map[string]any) []any {
	for _, key := range []string{"results", "proxies", "data", "list", "items", "records", "rows", "servers"} {
		v, ok := m[key]
		if !ok {
			continue
		}
		if arr, ok := v.([]any); ok {
			return arr
		}
		if sub, ok := v.(map[string]any); ok {
			if nested := extractArrayFromMap(sub); nested != nil {
				return nested
			}
			// Handle map-of-objects keyed by proxy ID (e.g. proxy-seller/proxy6 style).
			arr := make([]any, 0, len(sub))
			for _, elem := range sub {
				if _, isObj := elem.(map[string]any); isObj {
					arr = append(arr, elem)
				}
			}
			if len(arr) > 0 {
				return arr
			}
		}
	}
	return nil
}

func proxyFromMap(m map[string]any, defaultProto, defaultUser, defaultPass, defaultGeo string) (ParsedProxy, bool) {
	if valid, ok := m["valid"].(bool); ok && !valid {
		return ParsedProxy{}, false
	}
	if alive, ok := m["alive"].(bool); ok && !alive {
		return ParsedProxy{}, false
	}

	user := firstNonEmpty(strField(m, "username", "user", "login", "proxy_user"), defaultUser)
	pass := firstNonEmpty(strField(m, "password", "pass", "pwd", "proxy_pass"), defaultPass)
	geo := strings.ToUpper(firstNonEmpty(strField(m, "country_code", "countryCode", "country", "geo", "cc"), nestedGeo(m), defaultGeo))
	city := strField(m, "city", "city_name", "cityName")
	proto := strField(m, "protocol", "scheme", "type", "proxy_type")
	if proto == "" {
		if arr, ok := m["protocols"].([]any); ok {
			protos := make([]string, 0, len(arr))
			for _, a := range arr {
				if s, ok := a.(string); ok {
					protos = append(protos, s)
				}
			}
			proto = pickProtocol(protos, defaultProto)
			if proto == "" {
				return ParsedProxy{}, false
			}
		}
	}
	if strings.EqualFold(proto, "socks4") {
		return ParsedProxy{}, false
	}

	host := strField(m, "proxy_address", "ip", "host", "ip_address", "ipAddress", "address", "hostname")
	port := anyToPort(firstPresent(m, "port", "port_http", "http_port", "socks_port"))
	server := ""
	if host != "" && port > 0 {
		server = net.JoinHostPort(host, strconv.Itoa(port))
	} else {
		raw := strField(m, "proxy", "server", "url", "endpoint", "ipPort")
		if raw == "" {
			return ParsedProxy{}, false
		}
		p, ok := ParseProxyLine(raw, firstNonEmpty(proto, defaultProto), user, pass, geo)
		if !ok {
			return ParsedProxy{}, false
		}
		if city != "" {
			p.City = city
		}
		return p, true
	}

	return ParsedProxy{
		Server:   server,
		Protocol: normalizeProto(firstNonEmpty(proto, defaultProto)),
		Username: user,
		Password: pass,
		Geo:      geo,
		City:     city,
	}, true
}

func parseCSV(text, defaultProto, defaultUser, defaultPass, defaultGeo string) ([]ParsedProxy, int, error) {
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	records, err := r.ReadAll()
	if err != nil {
		return nil, 0, fmt.Errorf("parse csv: %w", err)
	}
	if len(records) == 0 {
		return nil, 0, nil
	}

	headerIdx := map[string]int{}
	startRow := 0
	if looksLikeHeader(records[0]) {
		startRow = 1
		for i, col := range records[0] {
			headerIdx[strings.ToLower(strings.TrimSpace(col))] = i
		}
	}

	out := make([]ParsedProxy, 0, len(records))
	skipped := 0
	for _, row := range records[startRow:] {
		if len(out) >= maxParsedProxies {
			break
		}
		if len(row) == 0 {
			continue
		}
		var p ParsedProxy
		var ok bool
		if len(headerIdx) > 0 {
			p, ok = proxyFromCSVHeaderRow(row, headerIdx, defaultProto, defaultUser, defaultPass, defaultGeo)
		} else {
			p, ok = proxyFromCSVPositional(row, defaultProto, defaultUser, defaultPass, defaultGeo)
		}
		if ok {
			out = append(out, p)
		} else {
			skipped++
		}
	}
	return out, skipped, nil
}

func looksLikeHeader(row []string) bool {
	if len(row) == 0 {
		return false
	}
	joined := strings.ToLower(strings.Join(row, ","))
	return strings.Contains(joined, "ip") || strings.Contains(joined, "host") || strings.Contains(joined, "server") || strings.Contains(joined, "port")
}

func proxyFromCSVHeaderRow(row []string, cols map[string]int, defaultProto, defaultUser, defaultPass, defaultGeo string) (ParsedProxy, bool) {
	get := func(names ...string) string {
		for _, n := range names {
			if idx, ok := cols[n]; ok && idx < len(row) {
				if v := strings.TrimSpace(row[idx]); v != "" {
					return v
				}
			}
		}
		return ""
	}
	proto := firstNonEmpty(get("protocol", "type", "scheme"), defaultProto)
	if strings.EqualFold(proto, "socks4") {
		return ParsedProxy{}, false
	}
	user := firstNonEmpty(get("username", "user", "login"), defaultUser)
	pass := firstNonEmpty(get("password", "pass", "pwd"), defaultPass)
	geo := strings.ToUpper(firstNonEmpty(get("country_code", "country", "geo", "cc"), defaultGeo))
	city := get("city")

	if server := get("server", "proxy", "endpoint"); server != "" {
		return ParseProxyLine(server, proto, user, pass, geo)
	}
	host := get("ip", "host", "address", "proxy_address")
	port := anyToPort(get("port"))
	if host == "" || port <= 0 {
		return ParsedProxy{}, false
	}
	return ParsedProxy{
		Server:   net.JoinHostPort(host, strconv.Itoa(port)),
		Protocol: normalizeProto(proto),
		Username: user,
		Password: pass,
		Geo:      geo,
		City:     city,
	}, true
}

func proxyFromCSVPositional(row []string, defaultProto, defaultUser, defaultPass, defaultGeo string) (ParsedProxy, bool) {
	server := strings.TrimSpace(row[0])
	if server == "" {
		return ParsedProxy{}, false
	}
	// Handle ip,port style CSV as well as server,proto,user,pass,geo.
	if len(row) >= 2 && !strings.Contains(server, ":") {
		if port := anyToPort(row[1]); port > 0 {
			proto := defaultProto
			if len(row) >= 3 && isProtocolToken(row[2]) {
				proto = row[2]
			}
			return ParsedProxy{
				Server:   net.JoinHostPort(server, strconv.Itoa(port)),
				Protocol: normalizeProto(proto),
				Username: defaultUser,
				Password: defaultPass,
				Geo:      strings.ToUpper(defaultGeo),
			}, true
		}
	}
	proto := defaultProto
	user := defaultUser
	pass := defaultPass
	geo := defaultGeo
	if len(row) >= 2 && row[1] != "" {
		proto = row[1]
	}
	if len(row) >= 3 && row[2] != "" {
		user = row[2]
	}
	if len(row) >= 4 && row[3] != "" {
		pass = row[3]
	}
	if len(row) >= 5 && row[4] != "" {
		geo = row[4]
	}
	return ParseProxyLine(server, proto, user, pass, geo)
}

func parseLines(text, defaultProto, defaultUser, defaultPass, defaultGeo string) ([]ParsedProxy, int, error) {
	lines := strings.Split(text, "\n")
	out := make([]ParsedProxy, 0, len(lines))
	skipped := 0
	for _, raw := range lines {
		if len(out) >= maxParsedProxies {
			break
		}
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if p, ok := ParseProxyLine(line, defaultProto, defaultUser, defaultPass, defaultGeo); ok {
			out = append(out, p)
		} else {
			skipped++
		}
	}
	return out, skipped, nil
}

// ParseProxyLine parses a single proxy line in any common provider format:
//   - scheme://user:pass@host:port|CC
//   - user:pass@host:port|CC
//   - host:port:user:pass
//   - user:pass:host:port
//   - host:port,protocol,user,pass,geo
//   - host:port|CC
//   - host:port
func ParseProxyLine(line, defaultProto, defaultUser, defaultPass, defaultGeo string) (ParsedProxy, bool) {
	s := strings.TrimSpace(line)
	if s == "" {
		return ParsedProxy{}, false
	}
	geo := strings.ToUpper(strings.TrimSpace(defaultGeo))
	if pipeIdx := strings.LastIndex(s, "|"); pipeIdx > 0 {
		geoPart := strings.ToUpper(strings.TrimSpace(s[pipeIdx+1:]))
		if geoPart != "" && len(geoPart) <= 8 {
			geo = geoPart
		}
		s = strings.TrimSpace(s[:pipeIdx])
	}

	proto := normalizeProto(defaultProto)
	user := defaultUser
	pass := defaultPass

	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" {
			return ParsedProxy{}, false
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme == "socks4" || (scheme != "http" && scheme != "https" && scheme != "socks5" && scheme != "socks5h") {
			return ParsedProxy{}, false
		}
		proto = models.ProxyProtocol(scheme)
		if u.User != nil {
			if uname := u.User.Username(); uname != "" {
				user = uname
			}
			if pw, has := u.User.Password(); has {
				pass = pw
			}
		}
		server := ensureValidHostPort(u.Host)
		if server == "" {
			return ParsedProxy{}, false
		}
		return ParsedProxy{Server: server, Protocol: proto, Username: user, Password: pass, Geo: geo}, true
	}

	if strings.Contains(s, ",") && !strings.Contains(s, "@") {
		parts := strings.Split(s, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return proxyFromCSVPositional(parts, string(proto), user, pass, geo)
	}

	if atIdx := strings.LastIndex(s, "@"); atIdx > 0 {
		authPart := s[:atIdx]
		hostPart := s[atIdx+1:]
		server := ensureValidHostPort(hostPart)
		if server == "" {
			return ParsedProxy{}, false
		}
		if colonIdx := strings.Index(authPart, ":"); colonIdx >= 0 {
			user = authPart[:colonIdx]
			pass = authPart[colonIdx+1:]
		} else if authPart != "" {
			user = authPart
		}
		return ParsedProxy{Server: server, Protocol: proto, Username: user, Password: pass, Geo: geo}, true
	}

	if server := ensureValidHostPort(s); server != "" {
		return ParsedProxy{Server: server, Protocol: proto, Username: user, Password: pass, Geo: geo}, true
	}

	parts := strings.Split(s, ":")
	if len(parts) == 4 {
		// host:port:user:pass
		if p := anyToPort(parts[1]); p > 0 && parts[0] != "" {
			return ParsedProxy{
				Server:   net.JoinHostPort(strings.TrimSpace(parts[0]), strconv.Itoa(p)),
				Protocol: proto,
				Username: parts[2],
				Password: parts[3],
				Geo:      geo,
			}, true
		}
		// user:pass:host:port
		if p := anyToPort(parts[3]); p > 0 && parts[2] != "" {
			return ParsedProxy{
				Server:   net.JoinHostPort(strings.TrimSpace(parts[2]), strconv.Itoa(p)),
				Protocol: proto,
				Username: parts[0],
				Password: parts[1],
				Geo:      geo,
			}, true
		}
	}

	return ParsedProxy{}, false
}

func ensureValidHostPort(hp string) string {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(hp))
	if err != nil || host == "" || portStr == "" {
		return ""
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return ""
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func pickProtocol(list []string, fallback string) string {
	// Prefer socks5 > https > http when multiple are supported.
	has := map[string]bool{}
	for _, p := range list {
		has[strings.ToLower(strings.TrimSpace(p))] = true
	}
	if has["socks5"] {
		return "socks5"
	}
	if has["https"] {
		return "https"
	}
	if has["http"] {
		return "http"
	}
	if len(list) > 0 {
		return ""
	}
	return fallback
}

func normalizeProto(raw string) models.ProxyProtocol {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "https":
		return models.ProxyHTTPS
	case "socks5":
		return models.ProxySOCKS5
	case "socks5h":
		return models.ProxySOCKS5H
	default:
		return models.ProxyHTTP
	}
}

func isProtocolToken(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "http", "https", "socks5", "socks5h":
		return true
	default:
		return false
	}
}

func anyToPort(v any) int {
	switch val := v.(type) {
	case int:
		if val >= 1 && val <= 65535 {
			return val
		}
	case float64:
		n := int(val)
		if n >= 1 && n <= 65535 {
			return n
		}
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err == nil && n >= 1 && n <= 65535 {
			return n
		}
	}
	return 0
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func firstPresent(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func nestedGeo(m map[string]any) string {
	if ipData, ok := m["ip_data"].(map[string]any); ok {
		if cc := strField(ipData, "countryCode", "country_code", "country"); cc != "" {
			return cc
		}
	}
	if geoObj, ok := m["geolocation"].(map[string]any); ok {
		if cc := strField(geoObj, "country_code", "countryCode", "iso_code"); cc != "" {
			return cc
		}
		if cObj, ok := geoObj["country"].(map[string]any); ok {
			if cc := strField(cObj, "iso_code", "code"); cc != "" {
				return cc
			}
		}
	}
	return ""
}
