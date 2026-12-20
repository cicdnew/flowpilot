package models

import "time"

// ProxyStatus indicates the health of a proxy.
type ProxyStatus string

const (
	ProxyStatusHealthy   ProxyStatus = "healthy"
	ProxyStatusUnhealthy ProxyStatus = "unhealthy"
	ProxyStatusUnknown   ProxyStatus = "unknown"
)

// ProxyProtocol is the supported proxy type.
type ProxyProtocol string

const (
	ProxyHTTP    ProxyProtocol = "http"
	ProxyHTTPS   ProxyProtocol = "https"
	ProxySOCKS5  ProxyProtocol = "socks5"
	ProxySOCKS5H ProxyProtocol = "socks5h"
)

// ProxyMode controls how browsers route proxy connections.
type ProxyMode string

const (
	ProxyModeAuto    ProxyMode = "auto"
	ProxyModeGateway ProxyMode = "gateway"
	ProxyModeDirect  ProxyMode = "direct"
)

// Proxy represents a proxy server in the pool.
type Proxy struct {
	ID                   string        `json:"id"`
	Server               string        `json:"server"` // host:port
	Protocol             ProxyProtocol `json:"protocol"`
	Username             string        `json:"username,omitempty"`
	Password             string        `json:"password,omitempty"`
	Geo                  string        `json:"geo,omitempty"` // country code
	City                 string        `json:"city,omitempty"`
	ProxyType            string        `json:"proxyType,omitempty"`
	ProviderID           string        `json:"providerId,omitempty"`
	ProviderName         string        `json:"providerName,omitempty"`
	ExitIP               string        `json:"exitIp,omitempty"`
	Status               ProxyStatus   `json:"status"`
	Latency              int           `json:"latency"` // ms, last measured
	SuccessRate          float64       `json:"successRate"`
	TotalUsed            int           `json:"totalUsed"`
	MaxRequestsPerMinute int           `json:"maxRequestsPerMinute,omitempty"`
	LastChecked          *time.Time    `json:"lastChecked,omitempty"`
	CreatedAt            time.Time     `json:"createdAt"`
	LocalEndpoint        string        `json:"localEndpoint,omitempty"`
	LocalEndpointOn      bool          `json:"localEndpointOn,omitempty"`
	LocalAuthEnabled     bool          `json:"localAuthEnabled,omitempty"`
	ActiveLocalUsers     int           `json:"activeLocalUsers,omitempty"`
	ActiveReservations   int           `json:"activeReservations,omitempty"`
}

// ProxyProviderConfig stores one configured proxy provider account/API source.
type ProxyProviderConfig struct {
	ID              string     `json:"id"`
	PresetID        string     `json:"presetId"`
	Name            string     `json:"name"`
	Category        string     `json:"category,omitempty"`
	SetupMode       string     `json:"setupMode"`
	Enabled         bool       `json:"enabled"`
	AuthType        string     `json:"authType,omitempty"`
	AuthHeaderName  string     `json:"authHeaderName,omitempty"`
	AuthQueryParam  string     `json:"authQueryParam,omitempty"`
	APIURL          string     `json:"apiUrl,omitempty"`
	APIKey          string     `json:"apiKey,omitempty"`
	Username        string     `json:"username,omitempty"`
	Password        string     `json:"password,omitempty"`
	GatewayHost     string     `json:"gatewayHost,omitempty"`
	GatewayPort     int        `json:"gatewayPort,omitempty"`
	Protocol        string     `json:"protocol,omitempty"`
	ProxyType       string     `json:"proxyType,omitempty"`
	Country         string     `json:"country,omitempty"`
	City            string     `json:"city,omitempty"`
	SessionCount    int        `json:"sessionCount,omitempty"`
	SessionTTL      string     `json:"sessionTtl,omitempty"`
	ResponseFormat  string     `json:"responseFormat,omitempty"`
	HTTPMethod      string     `json:"httpMethod,omitempty"`
	RequestBody     string     `json:"requestBody,omitempty"`
	AutoSyncMinutes int        `json:"autoSyncMinutes,omitempty"`
	CustomTemplate  string     `json:"customTemplate,omitempty"`
	LastSyncAt      *time.Time `json:"lastSyncAt,omitempty"`
	LastSyncCount   int        `json:"lastSyncCount,omitempty"`
	LastError       string     `json:"lastError,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
}

// ProviderSyncResult summarizes a proxy provider sync operation.
type ProviderSyncResult struct {
	ProviderID   string    `json:"providerId"`
	ProviderName string    `json:"providerName"`
	Fetched      int       `json:"fetched"`
	Added        int       `json:"added"`
	Updated      int       `json:"updated"`
	Skipped      int       `json:"skipped"`
	DurationMs   int64     `json:"durationMs"`
	SyncedAt     time.Time `json:"syncedAt"`
	Error        string    `json:"error,omitempty"`
}

// ProviderTestResult summarizes a connectivity test for a provider or proxy config.
type ProviderTestResult struct {
	OK          bool   `json:"ok"`
	LatencyMs   int64  `json:"latencyMs"`
	ExitIP      string `json:"exitIp,omitempty"`
	Country     string `json:"country,omitempty"`
	SampleProxy string `json:"sampleProxy,omitempty"`
	ProxyCount  int    `json:"proxyCount,omitempty"`
	Message     string `json:"message,omitempty"`
	Error       string `json:"error,omitempty"`
}

// ProxyEngineSettings holds tunable proxy engine & native routing options.
type ProxyEngineSettings struct {
	ProxyMode              ProxyMode        `json:"proxyMode"`
	Strategy               RotationStrategy `json:"strategy"`
	HealthCheckURL         string           `json:"healthCheckUrl"`
	HealthCheckInterval    int              `json:"healthCheckInterval"`
	HealthCheckConcurrency int              `json:"healthCheckConcurrency"`
	MaxFailures            int              `json:"maxFailures"`
	CooldownSeconds        int              `json:"cooldownSeconds"`
	AutoRotateOnFail       bool             `json:"autoRotateOnFail"`
	AutoSyncEnabled        bool             `json:"autoSyncEnabled"`
}

// ProxyCountryStats summarizes proxy capacity and pressure for one country pool.
type ProxyCountryStats struct {
	Country              string `json:"country"`
	Total                int    `json:"total"`
	Healthy              int    `json:"healthy"`
	ActiveReservations   int    `json:"activeReservations"`
	TotalUsed            int    `json:"totalUsed"`
	FallbackAssignments  int    `json:"fallbackAssignments"`
	ActiveLocalEndpoints int    `json:"activeLocalEndpoints"`
}

// ProxyRoutingPreset stores a reusable routing profile.
type ProxyRoutingPreset struct {
	ID              string               `json:"id"`
	Name            string               `json:"name"`
	RandomByCountry bool                 `json:"randomByCountry"`
	Country         string               `json:"country,omitempty"`
	Fallback        ProxyRoutingFallback `json:"fallback,omitempty"`
	CreatedAt       time.Time            `json:"createdAt"`
}

// LocalProxyGatewayStats summarizes runtime local gateway health.
type LocalProxyGatewayStats struct {
	ActiveEndpoints   int    `json:"activeEndpoints"`
	ActiveConnections int64  `json:"activeConnections"`
	TotalConnections  int64  `json:"totalConnections"`
	BytesRelayed      int64  `json:"bytesRelayed"`
	ListenerAddr      string `json:"listenerAddr,omitempty"`
	Multiplexed       bool   `json:"multiplexed"`
	EndpointCreations int64  `json:"endpointCreations"`
	EndpointReuses    int64  `json:"endpointReuses"`
	AuthFailures      int64  `json:"authFailures"`
	UpstreamFailures  int64  `json:"upstreamFailures"`
	LastError         string `json:"lastError,omitempty"`
}

// RotationStrategy controls how proxies are selected.
type RotationStrategy string

const (
	RotationRoundRobin    RotationStrategy = "round_robin"
	RotationRandom        RotationStrategy = "random"
	RotationLeastUsed     RotationStrategy = "least_used"
	RotationLowestLatency RotationStrategy = "lowest_latency"
	RotationWeightedBest  RotationStrategy = "weighted_best"
)

// ToProxyConfig converts a pool Proxy to a task-level ProxyConfig.
func (p *Proxy) ToProxyConfig() ProxyConfig {
	return ProxyConfig{
		Server:   p.Server,
		Protocol: p.Protocol,
		Username: p.Username,
		Password: p.Password,
		Geo:      p.Geo,
	}
}

// ProxyPoolConfig configures the proxy pool behavior.
type ProxyPoolConfig struct {
	Strategy               RotationStrategy `json:"strategy"`
	HealthCheckInterval    int              `json:"healthCheckInterval"` // seconds
	HealthCheckConcurrency int              `json:"healthCheckConcurrency,omitempty"`
	MaxFailures            int              `json:"maxFailures"`
	CooldownSeconds        int              `json:"cooldownSeconds,omitempty"`
	HealthCheckURL         string           `json:"healthCheckUrl"`
}
