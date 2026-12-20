package proxyprovider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"flowpilot/internal/crypto"
	"flowpilot/internal/database"
	"flowpilot/internal/models"
	"flowpilot/internal/proxy"
)

func TestCatalogHasOver100UniqueCleanProviders(t *testing.T) {
	all := AllPresets()
	if len(all) < 100 {
		t.Fatalf("expected 100+ providers, got %d", len(all))
	}
	seen := make(map[string]bool, len(all))
	disrupted := map[string]bool{
		"ipidea": true, "922proxy": true, "abcproxy": true, "cherryproxy": true,
		"ip2world": true, "lunaproxy": true, "piaproxy": true, "pia-s5": true,
		"pyproxy": true, "tabproxy": true, "netnut": true, "netnut-isp": true, "rsocks": true,
	}
	zeroKey := 0
	for _, p := range all {
		if p.ID == "" || p.Name == "" {
			t.Fatalf("provider missing id or name: %+v", p)
		}
		if seen[p.ID] {
			t.Fatalf("duplicate provider ID %q", p.ID)
		}
		seen[p.ID] = true
		if disrupted[strings.ToLower(p.ID)] {
			t.Fatalf("disrupted/seized provider %q must not be in active catalog", p.ID)
		}
		if p.OneClickZeroKey {
			zeroKey++
		}
	}
	if zeroKey < 5 {
		t.Fatalf("expected >=5 one-click zero-key providers, got %d", zeroKey)
	}
}

func TestFilterPresets(t *testing.T) {
	if got := FilterPresets("dataimpulse", "", "", ""); len(got) < 2 {
		t.Fatalf("expected DataImpulse presets, got %d", len(got))
	}
	if got := FilterPresets("", "free", "", ""); len(got) < 10 {
		t.Fatalf("expected >=10 free presets, got %d", len(got))
	}
	if got := FilterPresets("", "", "", string(SetupAPISync)); len(got) < 10 {
		t.Fatalf("expected >=10 api_sync presets, got %d", len(got))
	}
}

func TestParseProxyLineAllFormats(t *testing.T) {
	cases := []struct {
		name     string
		line     string
		server   string
		proto    models.ProxyProtocol
		user     string
		pass     string
		geo      string
		shouldOK bool
	}{
		{"url_socks5_geo", "socks5://alice:s3cr3t@1.2.3.4:1080|US", "1.2.3.4:1080", models.ProxySOCKS5, "alice", "s3cr3t", "US", true},
		{"url_socks5h", "socks5h://bob:pw@proxy.local:9050", "proxy.local:9050", models.ProxySOCKS5H, "bob", "pw", "", true},
		{"host_port_user_pass", "10.0.0.1:8080:myuser:mypass", "10.0.0.1:8080", models.ProxyHTTP, "myuser", "mypass", "", true},
		{"user_pass_host_port", "myuser:mypass:10.0.0.2:3128", "10.0.0.2:3128", models.ProxyHTTP, "myuser", "mypass", "", true},
		{"user_pass_at_host", "u:p@9.8.7.6:8000|DE", "9.8.7.6:8000", models.ProxyHTTP, "u", "p", "DE", true},
		{"csv_line", "5.5.5.5:8888,https,usr,pwd,gb", "5.5.5.5:8888", models.ProxyHTTPS, "usr", "pwd", "GB", true},
		{"plain_host_port", "2.2.2.2:8080|fr", "2.2.2.2:8080", models.ProxyHTTP, "", "", "FR", true},
		{"reject_socks4", "socks4://1.1.1.1:1080", "", "", "", "", "", false},
		{"reject_garbage", "not-a-proxy", "", "", "", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseProxyLine(tc.line, "http", "", "", "")
			if ok != tc.shouldOK {
				t.Fatalf("ok=%v, want %v (got=%+v)", ok, tc.shouldOK, got)
			}
			if !ok {
				return
			}
			if got.Server != tc.server || got.Protocol != tc.proto || got.Username != tc.user || got.Password != tc.pass || got.Geo != tc.geo {
				t.Fatalf("got %+v, want server=%s proto=%s user=%s pass=%s geo=%s", got, tc.server, tc.proto, tc.user, tc.pass, tc.geo)
			}
		})
	}
}

func TestParseJSONFormats(t *testing.T) {
	ws := `{"results":[{"proxy_address":"198.51.100.1","port":8080,"username":"u1","password":"p1","country_code":"us","valid":true},{"proxy_address":"198.51.100.2","port":8080,"valid":false}]}`
	items, skipped, err := ParseProxies([]byte(ws), FormatJSONWebshare, "http", "", "", "")
	if err != nil || len(items) != 1 || skipped != 1 || items[0].Geo != "US" || items[0].Username != "u1" {
		t.Fatalf("webshare parse failed: items=%+v skipped=%d err=%v", items, skipped, err)
	}

	gn := `{"data":[{"ip":"203.0.113.5","port":"1080","protocols":["http","socks5"],"country":"DE","city":"Berlin","latency":45}]}`
	items, _, err = ParseProxies([]byte(gn), FormatJSONGeonode, "http", "", "", "")
	if err != nil || len(items) != 1 || items[0].Protocol != models.ProxySOCKS5 || items[0].City != "Berlin" || items[0].Latency != 45 {
		t.Fatalf("geonode parse failed: items=%+v err=%v", items, err)
	}

	ps := `{"proxies":[{"proxy":"http://203.0.113.9:80","protocol":"http","ip":"203.0.113.9","port":80,"alive":true,"timeout":120,"ip_data":{"countryCode":"FR","city":"Paris"}}]}`
	items, _, err = ParseProxies([]byte(ps), FormatJSONProxyScrape, "http", "", "", "")
	if err != nil || len(items) != 1 || items[0].Geo != "FR" || items[0].City != "Paris" {
		t.Fatalf("proxyscrape parse failed: items=%+v err=%v", items, err)
	}

	px6 := `{"status":"yes","list":{"1":{"host":"192.0.2.1","port":"8000","user":"u","pass":"p","type":"socks","country":"gb","active":"1"}}}`
	items, _, err = ParseProxies([]byte(px6), FormatJSONProxy6, "http", "", "", "")
	if err != nil || len(items) != 1 || items[0].Protocol != models.ProxySOCKS5 || items[0].Geo != "GB" {
		t.Fatalf("proxy6 parse failed: items=%+v err=%v", items, err)
	}

	monosans := `[{"protocol":"http","ip":"192.0.2.2","port":8080,"geolocation":{"country":{"iso_code":"JP"}}}]`
	items, _, err = ParseProxies([]byte(monosans), FormatAuto, "http", "", "", "")
	if err != nil || len(items) != 1 || items[0].Geo != "JP" {
		t.Fatalf("monosans auto parse failed: items=%+v err=%v", items, err)
	}
}

func TestBuildGatewayProxiesStickySessions(t *testing.T) {
	preset := LookupPreset("dataimpulse")
	if preset == nil {
		t.Fatal("dataimpulse preset missing")
	}
	proxies, err := BuildGatewayProxies(models.ProxyProviderConfig{
		PresetID:     "dataimpulse",
		Username:     "mylogin",
		Password:     "mypass",
		Country:      "us",
		SessionCount: 5,
	}, preset)
	if err != nil {
		t.Fatalf("BuildGatewayProxies: %v", err)
	}
	if len(proxies) != 5 {
		t.Fatalf("expected 5 sticky sessions, got %d", len(proxies))
	}
	seenUsers := map[string]bool{}
	for _, p := range proxies {
		if p.Server != "gw.dataimpulse.com:823" {
			t.Fatalf("unexpected server %q", p.Server)
		}
		if !strings.Contains(p.Username, "mylogin__cr.us;sessid.") {
			t.Fatalf("unexpected rendered username %q", p.Username)
		}
		if seenUsers[p.Username] {
			t.Fatalf("duplicate sticky session username %q", p.Username)
		}
		seenUsers[p.Username] = true
	}
}

func TestSyncProviderFollowsPaginationAndPersists(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	crypto.ResetForTest()
	if err := crypto.InitKeyWithBytes(key); err != nil {
		t.Fatalf("init crypto: %v", err)
	}
	t.Cleanup(func() { crypto.ResetForTest() })

	db, err := database.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Token secret-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(`{"next":null,"results":[{"proxy_address":"198.51.100.2","port":8080,"username":"u2","password":"p2","country_code":"GB","valid":true}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"next":"` + srv.URL + `?page=2","results":[{"proxy_address":"198.51.100.1","port":8080,"username":"u1","password":"p1","country_code":"US","valid":true}]}`))
	}))
	defer srv.Close()

	pm := proxy.NewManager(db, models.ProxyPoolConfig{})
	defer pm.Stop()
	svc := NewService(db, pm)
	defer svc.Stop()

	cfg := models.ProxyProviderConfig{
		ID:             "prov-ws-test",
		PresetID:       "webshare",
		Name:           "Webshare Test",
		SetupMode:      string(SetupAPISync),
		Enabled:        true,
		AuthType:       string(AuthToken),
		APIURL:         srv.URL + "?page=1",
		APIKey:         "secret-key",
		Protocol:       "http",
		ResponseFormat: string(FormatJSONWebshare),
	}
	if err := db.CreateProxyProvider(context.Background(), cfg); err != nil {
		t.Fatalf("CreateProxyProvider: %v", err)
	}

	res, err := svc.SyncProvider(context.Background(), cfg.ID, false)
	if err != nil {
		t.Fatalf("SyncProvider: %v", err)
	}
	if res.Fetched != 2 || res.Added != 2 {
		t.Fatalf("unexpected sync result: %+v", res)
	}

	stored, err := db.ListProxies(context.Background())
	if err != nil {
		t.Fatalf("ListProxies: %v", err)
	}
	if len(stored) != 2 {
		t.Fatalf("expected 2 stored proxies, got %d", len(stored))
	}
	if stored[0].ProviderID != cfg.ID {
		t.Fatalf("expected provider_id %q, got %q", cfg.ID, stored[0].ProviderID)
	}
}
