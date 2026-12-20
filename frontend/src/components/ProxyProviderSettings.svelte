<script lang="ts">
  import { onMount } from 'svelte';
  import { ListProxies } from '../../wailsjs/go/main/App';
  import { proxies } from '../lib/store';
  import {
    deleteProxyProvider,
    getProxyEngineSettings,
    getProxyProviderCatalogStats,
    listConfiguredProxyProviders,
    listProxyProviderPresets,
    quickSetupProxyProvider,
    syncAllProxyProviders,
    syncProxyProvider,
    testConfiguredProxyProvider,
    testProxyProviderInput,
    toggleProxyProvider,
    updateProxyEngineSettings,
  } from '../lib/proxy-providers';
  import type {
    ProxyEngineSettings,
    ProxyMode,
    ProxyProviderCatalogStats,
    ProxyProviderInput,
    ProxyProviderPreset,
    ProxyProviderView,
    ProxyRotationStrategy,
    ProviderTestResult,
  } from '../lib/types';

  const categories = [
    { id: 'all', label: 'All' },
    { id: 'free', label: 'Free (No Key)' },
    { id: 'budget', label: 'Cheap / Budget' },
    { id: 'popular', label: 'Popular' },
    { id: 'residential', label: 'Residential' },
    { id: 'isp', label: 'ISP / Static' },
    { id: 'mobile', label: 'Mobile 4G/5G' },
    { id: 'datacenter', label: 'Datacenter' },
    { id: 'rising', label: 'Rising 2025–26' },
    { id: 'scraping_api', label: 'Scraping APIs' },
    { id: 'api_first', label: 'API / Custom' },
    { id: 'enterprise', label: 'Enterprise' },
  ];

  const healthCheckPresets = [
    { label: 'ipify JSON', url: 'https://api.ipify.org?format=json' },
    { label: 'Cloudflare', url: 'https://www.cloudflare.com/cdn-cgi/trace' },
    { label: 'ip-api JSON', url: 'http://ip-api.com/json' },
    { label: 'httpbin IP', url: 'https://httpbin.org/ip' },
  ];

  let presets: ProxyProviderPreset[] = [];
  let configured: ProxyProviderView[] = [];
  let stats: ProxyProviderCatalogStats = { total: 0, zeroKey: 0, apiSync: 0, gateway: 0, categories: {} };
  let engine: ProxyEngineSettings = {
    proxyMode: 'auto',
    strategy: 'weighted_best',
    healthCheckUrl: 'https://api.ipify.org?format=json',
    healthCheckInterval: 30,
    healthCheckConcurrency: 50,
    maxFailures: 2,
    cooldownSeconds: 60,
    autoRotateOnFail: true,
    autoSyncEnabled: true,
  };

  let searchQuery = '';
  let activeCategory = 'all';
  let activeSetupFilter = 'all';
  let showEngineSettings = false;
  let showAdvanced = false;

  let activePreset: ProxyProviderPreset | null = null;
  let editingProviderId = '';
  let form: ProxyProviderInput = { presetId: '' };

  let loading = false;
  let busyId = '';
  let savingEngine = false;
  let syncingAll = false;
  let testingForm = false;
  let savingForm = false;
  let statusMessage = '';
  let errorMessage = '';
  let testResult: ProviderTestResult | null = null;

  $: filteredPresets = presets.filter((p) => {
    if (activeCategory !== 'all' && p.category !== activeCategory) return false;
    if (activeSetupFilter === 'zero_key' && !p.oneClickZeroKey) return false;
    if (activeSetupFilter === 'api_sync' && p.setupMode !== 'api_sync') return false;
    if (activeSetupFilter === 'gateway_template' && p.setupMode !== 'gateway_template') return false;
    const q = searchQuery.trim().toLowerCase();
    if (!q) return true;
    const hay = `${p.id} ${p.name} ${p.website} ${p.category} ${p.highlights || ''} ${(p.proxyTypes || []).join(' ')}`.toLowerCase();
    return hay.includes(q);
  });

  $: totalSyncedProxies = configured.reduce((acc, p) => acc + (p.totalProxies || 0), 0);
  $: totalHealthyProxies = configured.reduce((acc, p) => acc + (p.healthyProxies || 0), 0);

  onMount(loadAll);

  function clearFeedback() {
    statusMessage = '';
    errorMessage = '';
  }

  async function refreshPool() {
    try {
      const list = await ListProxies();
      proxies.set(list || []);
    } catch {
      // Ignore secondary refresh error.
    }
  }

  async function loadAll() {
    loading = true;
    clearFeedback();
    try {
      const [presetList, catalogStats, configuredList, engineCfg] = await Promise.all([
        listProxyProviderPresets('', '', '', ''),
        getProxyProviderCatalogStats(),
        listConfiguredProxyProviders(),
        getProxyEngineSettings(),
      ]);
      presets = presetList || [];
      stats = catalogStats || stats;
      configured = configuredList || [];
      if (engineCfg) engine = engineCfg;
    } catch (err: any) {
      errorMessage = `Failed to load proxy providers: ${err?.message || err}`;
    } finally {
      loading = false;
    }
  }

  function openQuickSetup(preset: ProxyProviderPreset, existing?: ProxyProviderView) {
    clearFeedback();
    testResult = null;
    showAdvanced = false;
    activePreset = preset;
    editingProviderId = existing?.id || '';
    form = {
      id: existing?.id,
      presetId: preset.id,
      name: existing?.name || preset.name,
      setupMode: existing?.setupMode || preset.setupMode,
      enabled: existing?.enabled ?? true,
      authType: existing?.authType || preset.authType || 'userpass',
      authHeaderName: existing?.authHeaderName || preset.authHeaderName || '',
      authQueryParam: existing?.authQueryParam || preset.authQueryParam || '',
      apiUrl: existing?.apiUrl || preset.apiEndpoint || '',
      apiKey: '',
      username: existing?.username && !existing.hasUsername ? existing.username : '',
      password: '',
      gatewayHost: existing?.gatewayHost || preset.gatewayHost || '',
      gatewayPort: existing?.gatewayPort || preset.gatewayPort || 8080,
      protocol: existing?.protocol || preset.gatewayProtocol || (preset.protocols?.[0] || 'http'),
      proxyType: existing?.proxyType || (preset.proxyTypes?.[0] || 'residential'),
      country: existing?.country || '',
      city: existing?.city || '',
      sessionCount: existing?.sessionCount || 1,
      sessionTtl: existing?.sessionTtl || '10m',
      responseFormat: existing?.responseFormat || preset.responseFormat || 'auto',
      httpMethod: existing?.httpMethod || preset.httpMethod || 'GET',
      requestBody: existing?.requestBody || preset.requestBody || '',
      autoSyncMinutes: existing?.autoSyncMinutes ?? (preset.oneClickZeroKey ? 60 : 0),
      customTemplate: existing?.customTemplate || preset.usernameTemplate || '',
    };
  }

  function editConfigured(view: ProxyProviderView) {
    const preset = presets.find((p) => p.id === view.presetId) || {
      id: view.presetId,
      name: view.name,
      website: 'custom',
      category: view.category || 'api_first',
      tier: 'custom',
      startingPrice: 'Custom',
      protocols: ['http', 'https', 'socks5'],
      proxyTypes: [view.proxyType || 'residential'],
      setupMode: (view.setupMode as ProxyProviderPreset['setupMode']) || 'api_or_manual',
      authType: view.authType || 'bearer',
      supportsGeo: true,
      supportsSticky: true,
      supportsRotating: true,
      supportsFreeTier: false,
      supportsApi: true,
      verifiedEndpoint: false,
    };
    openQuickSetup(preset, view);
  }

  function closeQuickSetup() {
    activePreset = null;
    editingProviderId = '';
    testResult = null;
  }

  async function oneClickAddZeroKey(preset: ProxyProviderPreset) {
    busyId = preset.id;
    clearFeedback();
    try {
      const res = await quickSetupProxyProvider({
        presetId: preset.id,
        name: preset.name,
        setupMode: preset.setupMode,
        authType: 'none',
        apiUrl: preset.apiEndpoint,
        gatewayHost: preset.gatewayHost,
        gatewayPort: preset.gatewayPort,
        protocol: preset.gatewayProtocol || preset.protocols?.[0] || 'http',
        responseFormat: preset.responseFormat || 'auto',
        autoSyncMinutes: 60,
        sessionCount: 1,
      });
      statusMessage = `${preset.name} connected — fetched ${res.fetched}, added ${res.added} (${res.durationMs}ms)`;
      await Promise.all([loadProvidersOnly(), refreshPool()]);
    } catch (err: any) {
      errorMessage = `1-Click setup failed for ${preset.name}: ${err?.message || err}`;
    } finally {
      busyId = '';
    }
  }

  async function loadProvidersOnly() {
    configured = (await listConfiguredProxyProviders()) || [];
  }

  async function runFormTest() {
    testingForm = true;
    testResult = null;
    clearFeedback();
    try {
      testResult = await testProxyProviderInput(form);
    } catch (err: any) {
      testResult = { ok: false, latencyMs: 0, error: err?.message || String(err) };
    } finally {
      testingForm = false;
    }
  }

  async function saveAndSyncForm() {
    savingForm = true;
    clearFeedback();
    try {
      const res = await quickSetupProxyProvider(form);
      statusMessage = res.error
        ? `Saved ${form.name}, but sync reported: ${res.error}`
        : `${form.name} ready — ${res.added} added, ${res.updated} updated (${res.fetched} fetched in ${res.durationMs}ms)`;
      await Promise.all([loadProvidersOnly(), refreshPool()]);
      if (!res.error) closeQuickSetup();
    } catch (err: any) {
      errorMessage = `Failed to setup ${form.name}: ${err?.message || err}`;
    } finally {
      savingForm = false;
    }
  }

  async function syncOne(id: string) {
    busyId = id;
    clearFeedback();
    try {
      const res = await syncProxyProvider(id, true);
      statusMessage = `Synced ${res.providerName}: ${res.added} added, ${res.updated} updated (${res.fetched} total)`;
      await Promise.all([loadProvidersOnly(), refreshPool()]);
    } catch (err: any) {
      errorMessage = `Sync failed: ${err?.message || err}`;
    } finally {
      busyId = '';
    }
  }

  async function testOne(id: string) {
    busyId = id;
    clearFeedback();
    try {
      const res = await testConfiguredProxyProvider(id);
      if (res.ok) {
        statusMessage = `${res.message}${res.exitIp ? ` · Exit IP ${res.exitIp}` : ''}`;
      } else {
        errorMessage = res.error || 'Provider connectivity test failed';
      }
    } catch (err: any) {
      errorMessage = `Test failed: ${err?.message || err}`;
    } finally {
      busyId = '';
    }
  }

  async function toggleOne(view: ProxyProviderView) {
    busyId = view.id;
    clearFeedback();
    try {
      await toggleProxyProvider(view.id, !view.enabled);
      await loadProvidersOnly();
    } catch (err: any) {
      errorMessage = `Toggle failed: ${err?.message || err}`;
    } finally {
      busyId = '';
    }
  }

  async function removeOne(view: ProxyProviderView) {
    if (!confirm(`Remove ${view.name} and delete its ${view.totalProxies} synced proxies?`)) return;
    busyId = view.id;
    clearFeedback();
    try {
      await deleteProxyProvider(view.id, true);
      statusMessage = `Removed ${view.name}`;
      await Promise.all([loadProvidersOnly(), refreshPool()]);
    } catch (err: any) {
      errorMessage = `Delete failed: ${err?.message || err}`;
    } finally {
      busyId = '';
    }
  }

  async function syncAllNow() {
    syncingAll = true;
    clearFeedback();
    try {
      const results = await syncAllProxyProviders(false);
      const totalAdded = results.reduce((sum, r) => sum + (r.added || 0), 0);
      const totalFetched = results.reduce((sum, r) => sum + (r.fetched || 0), 0);
      statusMessage = `Synced ${results.length} provider(s): ${totalFetched} fetched, ${totalAdded} new`;
      await Promise.all([loadProvidersOnly(), refreshPool()]);
    } catch (err: any) {
      errorMessage = `Sync all failed: ${err?.message || err}`;
    } finally {
      syncingAll = false;
    }
  }

  async function saveEngine() {
    savingEngine = true;
    clearFeedback();
    try {
      engine = await updateProxyEngineSettings(engine);
      statusMessage = 'Native proxy engine & scaling settings applied live';
    } catch (err: any) {
      errorMessage = `Failed to save engine settings: ${err?.message || err}`;
    } finally {
      savingEngine = false;
    }
  }

  function formatRelative(iso?: string): string {
    if (!iso) return 'Never synced';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return iso;
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  }

  function badgeText(preset: ProxyProviderPreset): string {
    if (preset.oneClickZeroKey) return '1-Click Free';
    if (preset.setupMode === 'api_sync') return 'Auto API';
    if (preset.setupMode === 'gateway_template') return 'Gateway';
    return 'API / Manual';
  }
</script>

<section class="pp-root">
  <div class="pp-header">
    <div>
      <h3>Proxy Providers &amp; Native Engine ({stats.total || presets.length}+ Ready)</h3>
      <p class="pp-sub">
        Connect cheap, popular, mobile, ISP, datacenter, or zero-key free API providers in one click.
        Credentials are encrypted at rest (AES-GCM).
      </p>
    </div>
    <div class="pp-header-actions">
      <button type="button" class="btn-secondary btn-sm" on:click={() => (showEngineSettings = !showEngineSettings)}>
        {showEngineSettings ? 'Hide Engine' : 'Native Engine & Scaling'}
      </button>
      <button
        type="button"
        class="btn-secondary btn-sm"
        on:click={syncAllNow}
        disabled={syncingAll || configured.length === 0}
      >
        {syncingAll ? 'Syncing All...' : 'Sync All'}
      </button>
    </div>
  </div>

  <div class="pp-stats">
    <span class="stat-pill">{stats.total || presets.length} presets</span>
    <span class="stat-pill stat-pill--free">{stats.zeroKey} zero-key free</span>
    <span class="stat-pill">{stats.apiSync} auto-API</span>
    <span class="stat-pill">{stats.gateway} gateway templates</span>
    <span class="stat-pill stat-pill--active">{configured.length} connected</span>
    <span class="stat-pill stat-pill--healthy">{totalHealthyProxies}/{totalSyncedProxies} healthy IPs</span>
  </div>

  {#if errorMessage}<div class="pp-alert pp-alert--err" role="alert">{errorMessage}</div>{/if}
  {#if statusMessage}<div class="pp-alert pp-alert--ok" role="status">{statusMessage}</div>{/if}

  {#if showEngineSettings}
    <div class="pp-card">
      <div class="pp-card-head">
        <strong>Native Proxy Engine &amp; High-Scale Tuning</strong>
        <span class="pp-hint">Single-socket multiplexed gateway + atomic versioned cache</span>
      </div>
      <div class="pp-grid-3">
        <label class="pp-field">
          <span>Routing Mode</span>
          <select bind:value={engine.proxyMode}>
            <option value={'auto' as ProxyMode}>Auto (Native direct no-auth + Multiplexed gateway auth)</option>
            <option value={'gateway' as ProxyMode}>Always Local Multiplexed Gateway</option>
            <option value={'direct' as ProxyMode}>Always Direct Chrome (--proxy-server)</option>
          </select>
        </label>
        <label class="pp-field">
          <span>Selection Strategy</span>
          <select bind:value={engine.strategy}>
            <option value={'weighted_best' as ProxyRotationStrategy}>Weighted Best (Success + Latency)</option>
            <option value={'round_robin' as ProxyRotationStrategy}>Round Robin</option>
            <option value={'lowest_latency' as ProxyRotationStrategy}>Lowest Latency</option>
            <option value={'least_used' as ProxyRotationStrategy}>Least Used</option>
            <option value={'random' as ProxyRotationStrategy}>Random</option>
          </select>
        </label>
        <label class="pp-field">
          <span>Health Check Concurrency (1–200)</span>
          <input type="number" min="1" max="200" bind:value={engine.healthCheckConcurrency} />
        </label>
        <label class="pp-field">
          <span>Health Check Interval (s)</span>
          <input type="number" min="5" max="3600" bind:value={engine.healthCheckInterval} />
        </label>
        <label class="pp-field">
          <span>Max Failures Before Cooldown</span>
          <input type="number" min="1" max="20" bind:value={engine.maxFailures} />
        </label>
        <label class="pp-field">
          <span>Cooldown Seconds (0 = off)</span>
          <input type="number" min="0" max="3600" bind:value={engine.cooldownSeconds} />
        </label>
      </div>
      <div class="pp-health-row">
        <label class="pp-field" style="flex:1">
          <span>Health Check URL</span>
          <input bind:value={engine.healthCheckUrl} placeholder="https://api.ipify.org?format=json" />
        </label>
        <div class="pp-preset-btns">
          {#each healthCheckPresets as hp}
            <button type="button" class="chip-btn" on:click={() => (engine.healthCheckUrl = hp.url)}>{hp.label}</button>
          {/each}
        </div>
      </div>
      <div class="pp-footer-row">
        <div class="pp-toggles">
          <label class="checkbox"><input type="checkbox" bind:checked={engine.autoRotateOnFail} /> Auto-rotate on failure</label>
          <label class="checkbox"><input type="checkbox" bind:checked={engine.autoSyncEnabled} /> Background provider auto-sync</label>
        </div>
        <button type="button" class="btn-primary btn-sm" on:click={saveEngine} disabled={savingEngine}>
          {savingEngine ? 'Saving...' : 'Save Engine Settings'}
        </button>
      </div>
    </div>
  {/if}

  {#if configured.length > 0}
    <div class="pp-card">
      <div class="pp-card-head">
        <strong>Connected Providers ({configured.length})</strong>
      </div>
      <div class="pp-connected-grid">
        {#each configured as item (item.id)}
          <div class="connected-item" class:disabled={!item.enabled}>
            <div class="connected-top">
              <div>
                <div class="connected-name">{item.name}</div>
                <div class="connected-meta">
                  <span class={item.lastError ? 'text-err' : 'text-ok'}>
                    {item.lastError ? 'Error' : item.enabled ? 'Active' : 'Paused'}
                  </span>
                  · {item.healthyProxies}/{item.totalProxies} healthy
                  · {item.setupMode === 'api_sync' ? 'API' : 'Gateway'}
                  · Sync: {formatRelative(item.lastSyncAt)}
                  {#if (item.autoSyncMinutes || 0) > 0} (every {item.autoSyncMinutes}m){/if}
                </div>
              </div>
              <div class="connected-actions">
                <button type="button" class="btn-secondary btn-sm" on:click={() => syncOne(item.id)} disabled={busyId === item.id}>
                  {busyId === item.id ? '...' : 'Sync'}
                </button>
                <button type="button" class="btn-secondary btn-sm" on:click={() => testOne(item.id)} disabled={busyId === item.id}>Test</button>
                <button type="button" class="btn-secondary btn-sm" on:click={() => toggleOne(item)} disabled={busyId === item.id}>
                  {item.enabled ? 'Pause' : 'Enable'}
                </button>
                <button type="button" class="btn-secondary btn-sm" on:click={() => editConfigured(item)}>Edit</button>
                <button type="button" class="btn-danger btn-sm" on:click={() => removeOne(item)} disabled={busyId === item.id}>Del</button>
              </div>
            </div>
            {#if item.lastError}
              <div class="connected-err">{item.lastError}</div>
            {/if}
          </div>
        {/each}
      </div>
    </div>
  {/if}

  {#if activePreset}
    <div class="pp-card pp-setup-card">
      <div class="pp-card-head">
        <div>
          <strong>{editingProviderId ? 'Edit' : '1-Click Setup'}: {activePreset.name}</strong>
          <div class="pp-hint">{activePreset.setupHint || activePreset.highlights}</div>
        </div>
        <button type="button" class="btn-secondary btn-sm" on:click={closeQuickSetup}>Close</button>
      </div>

      <div class="pp-grid-3">
        <label class="pp-field">
          <span>Display Name</span>
          <input bind:value={form.name} />
        </label>

        {#if form.setupMode === 'api_sync' || form.setupMode === 'api_or_manual'}
          <label class="pp-field">
            <span>API URL</span>
            <input bind:value={form.apiUrl} placeholder="https://..." />
          </label>
          {#if form.authType !== 'none' && form.authType !== 'userpass'}
            <label class="pp-field">
              <span>API Key {editingProviderId ? '(blank keeps saved)' : ''}</span>
              <input type="password" bind:value={form.apiKey} placeholder="Paste API key" />
            </label>
          {/if}
        {/if}

        {#if form.setupMode === 'gateway_template' || form.setupMode === 'api_or_manual'}
          <label class="pp-field">
            <span>Gateway Host</span>
            <input bind:value={form.gatewayHost} placeholder="gw.provider.com" />
          </label>
          <label class="pp-field">
            <span>Port</span>
            <input type="number" min="1" max="65535" bind:value={form.gatewayPort} />
          </label>
          <label class="pp-field">
            <span>Protocol</span>
            <select bind:value={form.protocol}>
              <option value="http">HTTP</option>
              <option value="https">HTTPS</option>
              <option value="socks5">SOCKS5</option>
              <option value="socks5h">SOCKS5H (Remote DNS)</option>
            </select>
          </label>
          {#if form.authType !== 'none'}
            <label class="pp-field">
              <span>Username {editingProviderId ? '(blank keeps saved)' : ''}</span>
              <input bind:value={form.username} placeholder="Proxy username" />
            </label>
            <label class="pp-field">
              <span>Password {editingProviderId ? '(blank keeps saved)' : ''}</span>
              <input type="password" bind:value={form.password} placeholder="Proxy password" />
            </label>
          {/if}
          <label class="pp-field">
            <span>Sticky Sessions (1 = rotating)</span>
            <input type="number" min="1" max="200" bind:value={form.sessionCount} />
          </label>
        {/if}

        <label class="pp-field">
          <span>Country Code (optional)</span>
          <input bind:value={form.country} placeholder="US, GB, DE..." maxlength="4" />
        </label>

        <label class="pp-field">
          <span>Auto-Sync Interval</span>
          <select bind:value={form.autoSyncMinutes}>
            <option value={0}>Manual only</option>
            <option value={15}>Every 15 min</option>
            <option value={60}>Every 1 hour</option>
            <option value={360}>Every 6 hours</option>
            <option value={1440}>Daily</option>
          </select>
        </label>
      </div>

      <div class="pp-adv-toggle">
        <button type="button" class="chip-btn" on:click={() => (showAdvanced = !showAdvanced)}>
          {showAdvanced ? 'Hide Advanced' : 'Advanced (Mode / Auth / Template)'}
        </button>
      </div>

      {#if showAdvanced}
        <div class="pp-grid-3" style="margin-top:8px">
          <label class="pp-field">
            <span>Setup Mode</span>
            <select bind:value={form.setupMode}>
              <option value="api_sync">API Sync</option>
              <option value="gateway_template">Gateway Template</option>
              <option value="api_or_manual">Auto (API URL or Gateway)</option>
            </select>
          </label>
          <label class="pp-field">
            <span>Auth Mode</span>
            <select bind:value={form.authType}>
              <option value="none">None</option>
              <option value="bearer">Bearer Header</option>
              <option value="token">Token Header</option>
              <option value="header">Custom Header</option>
              <option value="query_param">Query Param</option>
              <option value="path_param">Path &#123;api_key&#125;</option>
              <option value="basic">HTTP Basic</option>
              <option value="userpass">Proxy User:Pass</option>
            </select>
          </label>
          <label class="pp-field">
            <span>Response Format</span>
            <select bind:value={form.responseFormat}>
              <option value="auto">Auto-Detect</option>
              <option value="json_generic">Generic JSON</option>
              <option value="json_webshare">Webshare JSON</option>
              <option value="json_geonode">GeoNode JSON</option>
              <option value="json_proxyscrape">ProxyScrape JSON</option>
              <option value="json_proxy6">Proxy6 JSON</option>
              <option value="plain_text">Plain Text Lines</option>
              <option value="csv">CSV</option>
            </select>
          </label>
          {#if form.authType === 'header'}
            <label class="pp-field">
              <span>Auth Header Name</span>
              <input bind:value={form.authHeaderName} placeholder="X-API-Key" />
            </label>
          {/if}
          {#if form.authType === 'query_param'}
            <label class="pp-field">
              <span>Query Param Name</span>
              <input bind:value={form.authQueryParam} placeholder="api_key" />
            </label>
          {/if}
          <label class="pp-field">
            <span>Username Template (optional)</span>
            <input bind:value={form.customTemplate} placeholder={'{user}-country-{country}-session-{session}'} />
          </label>
        </div>
      {/if}

      {#if testResult}
        <div class="pp-alert" class:pp-alert--ok={testResult.ok} class:pp-alert--err={!testResult.ok}>
          {#if testResult.ok}
            {testResult.message}
            {#if testResult.exitIp} · Exit IP: <strong>{testResult.exitIp}</strong>{/if}
            {#if testResult.sampleProxy} · Sample: {testResult.sampleProxy}{/if}
          {:else}
            {testResult.error || 'Connection test failed'}
          {/if}
        </div>
      {/if}

      <div class="pp-footer-row">
        <span class="pp-hint">
          {#if activePreset.apiDocsUrl}Docs: {activePreset.apiDocsUrl}{/if}
        </span>
        <div class="connected-actions">
          <button type="button" class="btn-secondary btn-sm" on:click={runFormTest} disabled={testingForm}>
            {testingForm ? 'Testing...' : 'Test Connection'}
          </button>
          <button type="button" class="btn-primary btn-sm" on:click={saveAndSyncForm} disabled={savingForm}>
            {savingForm ? 'Connecting...' : 'Save & Sync Now'}
          </button>
        </div>
      </div>
    </div>
  {/if}

  <div class="pp-card">
    <div class="pp-filters">
      <input
        class="pp-search"
        bind:value={searchQuery}
        placeholder="Search 150+ providers (e.g. webshare, dataimpulse, evomi, decodo, free, socks5, mobile...)"
      />
      <select bind:value={activeSetupFilter} style="max-width:190px">
        <option value="all">All setup types</option>
        <option value="zero_key">1-Click Zero-Key Free</option>
        <option value="api_sync">API Auto-Sync</option>
        <option value="gateway_template">Gateway Template</option>
      </select>
    </div>

    <div class="pp-cat-row">
      {#each categories as cat}
        <button
          type="button"
          class="chip-btn"
          class:active={activeCategory === cat.id}
          on:click={() => (activeCategory = cat.id)}
        >
          {cat.label}
        </button>
      {/each}
    </div>

    {#if activeCategory === 'free' || activeSetupFilter === 'zero_key'}
      <div class="pp-alert pp-alert--warn">
        Public free proxies rotate quickly and are operated by third parties. Never send logins, cookies, or private data through free proxies — use them for non-sensitive testing only.
      </div>
    {/if}

    {#if loading}
      <div class="pp-hint" style="padding:16px;text-align:center;">Loading provider catalog...</div>
    {:else}
      <div class="pp-hint" style="margin-bottom:8px;">Showing {filteredPresets.length} of {presets.length} providers</div>
      <div class="pp-catalog-grid">
        {#each filteredPresets as preset (preset.id)}
          <div class="preset-card" class:featured={preset.featured}>
            <div class="preset-head">
              <div>
                <div class="preset-name">{preset.name}</div>
                <div class="preset-site">{preset.website}</div>
              </div>
              <span
                class="preset-badge"
                class:badge-free={preset.oneClickZeroKey}
                class:badge-api={preset.setupMode === 'api_sync' && !preset.oneClickZeroKey}
                class:badge-gw={preset.setupMode === 'gateway_template'}
              >
                {badgeText(preset)}
              </span>
            </div>
            <div class="preset-price">{preset.startingPrice}</div>
            <div class="preset-desc">{preset.highlights || ''}</div>
            <div class="preset-tags">
              {#each preset.protocols.slice(0, 3) as proto}
                <span class="mini-tag">{proto.toUpperCase()}</span>
              {/each}
              {#if preset.verifiedEndpoint}<span class="mini-tag mini-tag--ok">Verified</span>{/if}
              {#if preset.supportsSticky}<span class="mini-tag">Sticky</span>{/if}
            </div>
            <div class="preset-actions">
              {#if preset.oneClickZeroKey}
                <button
                  type="button"
                  class="btn-primary btn-sm"
                  style="width:100%"
                  on:click={() => oneClickAddZeroKey(preset)}
                  disabled={busyId === preset.id}
                >
                  {busyId === preset.id ? 'Syncing...' : '1-Click Add & Sync'}
                </button>
              {:else}
                <button
                  type="button"
                  class="btn-secondary btn-sm"
                  style="width:100%"
                  on:click={() => openQuickSetup(preset)}
                >
                  Quick Setup
                </button>
              {/if}
            </div>
          </div>
        {:else}
          <div class="pp-hint" style="padding:20px;grid-column:1 / -1;text-align:center;">
            No providers match "{searchQuery}". Clear filters or pick "Custom Provider (Any REST API)".
          </div>
        {/each}
      </div>
    {/if}
  </div>
</section>

<style>
  .pp-root {
    display: flex;
    flex-direction: column;
    gap: 12px;
    padding: 16px;
    width: 100%;
  }
  .pp-header {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    gap: 12px;
    flex-wrap: wrap;
  }
  .pp-header h3 {
    margin: 0 0 4px;
    font-size: 17px;
  }
  .pp-sub {
    margin: 0;
    font-size: 12px;
    color: var(--text-muted);
  }
  .pp-header-actions {
    display: flex;
    gap: 8px;
  }
  .pp-stats {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }
  .stat-pill {
    font-size: 11px;
    padding: 3px 9px;
    border-radius: 999px;
    border: 1px solid var(--border);
    background: var(--bg-secondary);
    color: var(--text-secondary);
  }
  .stat-pill--free {
    color: #34d399;
    border-color: rgba(52, 211, 153, 0.35);
  }
  .stat-pill--active {
    color: #93c5fd;
    border-color: rgba(96, 165, 250, 0.35);
  }
  .stat-pill--healthy {
    color: #4ade80;
    border-color: rgba(74, 222, 128, 0.35);
  }
  .pp-card {
    background: var(--bg-secondary);
    border: 1px solid var(--border);
    border-radius: var(--radius);
    padding: 14px;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }
  .pp-setup-card {
    border-color: rgba(96, 165, 250, 0.5);
  }
  .pp-card-head {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    gap: 12px;
  }
  .pp-hint {
    font-size: 11px;
    color: var(--text-muted);
  }
  .pp-grid-3 {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(210px, 1fr));
    gap: 10px;
  }
  .pp-field {
    display: flex;
    flex-direction: column;
    gap: 4px;
    font-size: 12px;
  }
  .pp-field span {
    font-weight: 600;
    color: var(--text-muted);
    font-size: 11px;
  }
  .pp-health-row {
    display: flex;
    flex-wrap: wrap;
    gap: 10px;
    align-items: flex-end;
  }
  .pp-preset-btns {
    display: flex;
    gap: 6px;
    flex-wrap: wrap;
  }
  .pp-footer-row {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 10px;
    flex-wrap: wrap;
  }
  .pp-toggles {
    display: flex;
    gap: 14px;
    flex-wrap: wrap;
    font-size: 12px;
  }
  .checkbox {
    display: flex;
    align-items: center;
    gap: 6px;
  }
  .pp-alert {
    padding: 8px 12px;
    border-radius: 8px;
    font-size: 12px;
    border: 1px solid var(--border);
  }
  .pp-alert--ok {
    color: #86efac;
    border-color: rgba(34, 197, 94, 0.35);
    background: rgba(20, 83, 45, 0.25);
  }
  .pp-alert--err {
    color: #fca5a5;
    border-color: rgba(239, 68, 68, 0.35);
    background: rgba(127, 29, 29, 0.28);
  }
  .pp-alert--warn {
    color: #fde68a;
    border-color: rgba(245, 158, 11, 0.35);
    background: rgba(120, 53, 15, 0.25);
  }
  .pp-connected-grid {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }
  .connected-item {
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 10px 12px;
    background: var(--bg-primary);
  }
  .connected-item.disabled {
    opacity: 0.7;
  }
  .connected-top {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 10px;
    flex-wrap: wrap;
  }
  .connected-name {
    font-size: 13px;
    font-weight: 600;
  }
  .connected-meta {
    font-size: 11px;
    color: var(--text-muted);
    margin-top: 2px;
  }
  .connected-actions {
    display: flex;
    gap: 6px;
    flex-wrap: wrap;
  }
  .connected-err {
    font-size: 11px;
    color: #fca5a5;
    margin-top: 6px;
  }
  .text-ok { color: #4ade80; }
  .text-err { color: #f87171; }
  .pp-filters {
    display: flex;
    gap: 8px;
    flex-wrap: wrap;
  }
  .pp-search {
    flex: 1;
    min-width: 240px;
  }
  .pp-cat-row {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }
  .chip-btn {
    font-size: 11px;
    padding: 4px 10px;
    border-radius: 999px;
    border: 1px solid var(--border);
    background: var(--bg-primary);
    color: var(--text-secondary);
    cursor: pointer;
  }
  .chip-btn.active {
    background: rgba(59, 130, 246, 0.25);
    border-color: rgba(96, 165, 250, 0.6);
    color: #dbeafe;
  }
  .pp-catalog-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(230px, 1fr));
    gap: 10px;
    max-height: 520px;
    overflow-y: auto;
    padding-right: 4px;
  }
  .preset-card {
    border: 1px solid var(--border);
    border-radius: 10px;
    padding: 11px;
    background: var(--bg-primary);
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .preset-card.featured {
    border-color: rgba(96, 165, 250, 0.35);
  }
  .preset-head {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    gap: 6px;
  }
  .preset-name {
    font-size: 13px;
    font-weight: 600;
    line-height: 1.25;
  }
  .preset-site {
    font-size: 11px;
    color: var(--text-muted);
  }
  .preset-badge {
    font-size: 10px;
    padding: 2px 7px;
    border-radius: 999px;
    white-space: nowrap;
    border: 1px solid var(--border);
    color: var(--text-secondary);
  }
  .badge-free {
    color: #34d399;
    border-color: rgba(52, 211, 153, 0.4);
  }
  .badge-api {
    color: #93c5fd;
    border-color: rgba(96, 165, 250, 0.4);
  }
  .badge-gw {
    color: #c4b5fd;
    border-color: rgba(167, 139, 250, 0.4);
  }
  .preset-price {
    font-size: 11px;
    font-weight: 600;
    color: #cbd5e1;
  }
  .preset-desc {
    font-size: 11px;
    color: var(--text-muted);
    line-height: 1.35;
    flex: 1;
  }
  .preset-tags {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
  }
  .mini-tag {
    font-size: 10px;
    padding: 1px 6px;
    border-radius: 4px;
    background: var(--bg-secondary);
    color: var(--text-muted);
    border: 1px solid var(--border);
  }
  .mini-tag--ok {
    color: #4ade80;
    border-color: rgba(74, 222, 128, 0.35);
  }
  .pp-adv-toggle {
    display: flex;
    justify-content: flex-start;
  }
</style>
