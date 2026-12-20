package proxyprovider

import "flowpilot/internal/models"

// SetupMode describes how a provider preset is configured with 1 click.
type SetupMode string

const (
	// SetupAPISync fetches live proxy lists from the provider's verified REST/list API.
	SetupAPISync SetupMode = "api_sync"
	// SetupGateway builds rotating or multi-session sticky proxies from a verified gateway host/port.
	SetupGateway SetupMode = "gateway_template"
	// SetupAPIOrManual lets the user paste an account-specific API URL or gateway host:port + credentials.
	SetupAPIOrManual SetupMode = "api_or_manual"
)

// AuthType specifies how FlowPilot authenticates against a provider API or gateway.
type AuthType string

const (
	AuthNone       AuthType = "none"
	AuthBearer     AuthType = "bearer"
	AuthHeader     AuthType = "header"
	AuthToken      AuthType = "token" // Authorization: Token <key>
	AuthQueryParam AuthType = "query_param"
	AuthPathParam  AuthType = "path_param" // {api_key} inside APIEndpoint
	AuthBasic      AuthType = "basic"
	AuthUserPass   AuthType = "userpass"
)

// ResponseFormat controls how fetched API payloads are parsed into proxies.
type ResponseFormat string

const (
	FormatAuto        ResponseFormat = "auto"
	FormatJSONWebshare ResponseFormat = "json_webshare"
	FormatJSONGeonode ResponseFormat = "json_geonode"
	FormatJSONProxyScrape ResponseFormat = "json_proxyscrape"
	FormatJSONProxy6  ResponseFormat = "json_proxy6"
	FormatJSONGeneric ResponseFormat = "json_generic"
	FormatJSONZones   ResponseFormat = "json_zones"
	FormatPlainText   ResponseFormat = "plain_text"
	FormatCSV         ResponseFormat = "csv"
)

// ProviderPreset holds metadata and verified integration defaults for one proxy provider.
type ProviderPreset struct {
	ID                  string         `json:"id"`
	Name                string         `json:"name"`
	Website             string         `json:"website"`
	Category            string         `json:"category"` // free, budget, popular, enterprise, residential, mobile, isp, datacenter, rising, scraping_api
	Tier                string         `json:"tier"`     // free, ultra_cheap, budget, mid, enterprise
	StartingPrice       string         `json:"startingPrice"`
	Protocols           []string       `json:"protocols"`
	ProxyTypes          []string       `json:"proxyTypes"`
	SetupMode           SetupMode      `json:"setupMode"`
	AuthType            AuthType       `json:"authType"`
	AuthHeaderName      string         `json:"authHeaderName,omitempty"`
	AuthQueryParam      string         `json:"authQueryParam,omitempty"`
	APIEndpoint         string         `json:"apiEndpoint,omitempty"`
	APIDocsURL          string         `json:"apiDocsUrl,omitempty"`
	HTTPMethod          string         `json:"httpMethod,omitempty"`
	RequestBody         string         `json:"requestBody,omitempty"`
	ResponseFormat      ResponseFormat `json:"responseFormat,omitempty"`
	GatewayHost         string         `json:"gatewayHost,omitempty"`
	GatewayPort         int            `json:"gatewayPort,omitempty"`
	GatewayProtocol     string         `json:"gatewayProtocol,omitempty"`
	UsernameTemplate    string         `json:"usernameTemplate,omitempty"`
	SupportsGeo         bool           `json:"supportsGeo"`
	SupportsSticky      bool           `json:"supportsSticky"`
	SupportsRotating    bool           `json:"supportsRotating"`
	SupportsFreeTier    bool           `json:"supportsFreeTier"`
	SupportsAPI         bool           `json:"supportsApi"`
	VerifiedEndpoint    bool           `json:"verifiedEndpoint"`
	Featured            bool           `json:"featured,omitempty"`
	OneClickZeroKey     bool           `json:"oneClickZeroKey,omitempty"`
	Highlights          string         `json:"highlights,omitempty"`
	SetupHint           string         `json:"setupHint,omitempty"`
}

// ParsedProxy is a normalized proxy record parsed from any API or text response.
type ParsedProxy struct {
	Server    string
	Protocol  models.ProxyProtocol
	Username  string
	Password  string
	Geo       string
	City      string
	ProxyType string
	Latency   int
}
