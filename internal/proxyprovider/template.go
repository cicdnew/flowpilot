package proxyprovider

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"strings"

	"flowpilot/internal/models"
)

const maxGeneratedSessions = 200

// BuildGatewayProxies generates 1 rotating proxy or N unique sticky-session proxies
// from a provider gateway configuration and username template.
func BuildGatewayProxies(cfg models.ProxyProviderConfig, preset *ProviderPreset) ([]ParsedProxy, error) {
	host := strings.TrimSpace(cfg.GatewayHost)
	port := cfg.GatewayPort
	if host == "" && preset != nil {
		host = preset.GatewayHost
	}
	if port <= 0 && preset != nil {
		port = preset.GatewayPort
	}
	if host == "" || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("gateway host and valid port (1-65535) are required")
	}

	proto := cfg.Protocol
	if proto == "" && preset != nil {
		proto = preset.GatewayProtocol
	}
	normalizedProto := normalizeProto(proto)
	server := net.JoinHostPort(host, strconv.Itoa(port))

	template := strings.TrimSpace(cfg.CustomTemplate)
	if template == "" && preset != nil {
		template = preset.UsernameTemplate
	}

	count := cfg.SessionCount
	if count <= 0 {
		count = 1
	}
	if count > maxGeneratedSessions {
		count = maxGeneratedSessions
	}

	country := strings.ToUpper(strings.TrimSpace(cfg.Country))
	city := strings.TrimSpace(cfg.City)
	ttl := strings.TrimSpace(cfg.SessionTTL)
	if ttl == "" {
		ttl = "10m"
	}
	baseUser := strings.TrimSpace(cfg.Username)
	pass := cfg.Password
	if pass == "" && cfg.APIKey != "" {
		pass = cfg.APIKey
	}

	out := make([]ParsedProxy, 0, count)
	for i := 0; i < count; i++ {
		sessionID := randomSessionToken(i)
		user := renderUsername(template, baseUser, country, city, sessionID, ttl, count > 1)
		out = append(out, ParsedProxy{
			Server:    server,
			Protocol:  normalizedProto,
			Username:  user,
			Password:  pass,
			Geo:       country,
			City:      city,
			ProxyType: firstNonEmpty(cfg.ProxyType, "residential"),
		})
	}
	return out, nil
}

func renderUsername(template, user, country, city, sessionID, ttl string, includeSession bool) string {
	if template == "" || user == "" {
		return user
	}
	countryLower := strings.ToLower(country)
	cityClean := strings.ToLower(strings.ReplaceAll(city, " ", "_"))

	rendered := template
	rendered = strings.ReplaceAll(rendered, "{user}", user)
	rendered = strings.ReplaceAll(rendered, "{COUNTRY}", country)
	rendered = strings.ReplaceAll(rendered, "{country}", countryLower)
	rendered = strings.ReplaceAll(rendered, "{city}", cityClean)
	rendered = strings.ReplaceAll(rendered, "{ttl}", ttl)
	if includeSession {
		rendered = strings.ReplaceAll(rendered, "{session}", sessionID)
	} else {
		// Remove session segments cleanly when user only wants a single rotating entry.
		for _, tok := range []string{
			"-session-{session}",
			"_session-{session}",
			"-sessid-{session}",
			";sessid.{session}",
			"-lifetime-{ttl}",
			"_lifetime-{ttl}",
			"-sesstime-{ttl}",
		} {
			rendered = strings.ReplaceAll(rendered, tok, "")
		}
		rendered = strings.ReplaceAll(rendered, "{session}", "")
	}

	// Clean up optional empty country/city modifiers left behind when omitted.
	if country == "" {
		for _, tok := range []string{
			"-country-",
			"_country-",
			"-cc-",
			"__cr.;",
			"__cr.",
			";cr.",
		} {
			rendered = strings.ReplaceAll(rendered, tok, "")
		}
	}
	if cityClean == "" {
		for _, tok := range []string{"-city-", "_city-", ";city."} {
			rendered = strings.ReplaceAll(rendered, tok, "")
		}
	}
	rendered = strings.TrimRight(rendered, "-_;.")
	if rendered == "" {
		return user
	}
	return rendered
}

func randomSessionToken(idx int) string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("s%d", idx+1)
	}
	return fmt.Sprintf("%s%d", hex.EncodeToString(buf), idx+1)
}

// NormalizeProxyType returns a clean label for UI badges.
func NormalizeProxyType(cfg models.ProxyProviderConfig, preset *ProviderPreset) string {
	if strings.TrimSpace(cfg.ProxyType) != "" {
		return strings.TrimSpace(cfg.ProxyType)
	}
	if preset != nil && len(preset.ProxyTypes) > 0 {
		return preset.ProxyTypes[0]
	}
	return "http"
}
