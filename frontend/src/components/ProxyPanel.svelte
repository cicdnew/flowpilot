<script lang="ts">
  import { onMount } from 'svelte';
  import { activeTab, proxies } from '../lib/store';
  import { AddProxy, AddProxyWithRateLimit, CheckProxiesHealth, ListProxies, DeleteProxy, ListProxyCountryStats, CreateProxyRoutingPreset, ListProxyRoutingPresets, DeleteProxyRoutingPreset, GetLocalProxyGatewayStats } from '../../wailsjs/go/main/App';
  import { bulkImportProxyText, testSingleProxy } from '../lib/proxy-providers';
  import type { ProxyCountryStats, ProxyRoutingPreset, ProxyRoutingFallback, LocalProxyGatewayStats } from '../lib/types';

  let server = '';
  let protocol = 'http';
  let username = '';
  let password = '';
  let geo = '';
  let maxRequestsPerMinute = 0;
  let bulkLines = '';
  let bulkImporting = false;
  let checkingHealth = false;
  let healthMessage = '';
  let errorMessage = '';
  let adding = false;
  let countryStats: ProxyCountryStats[] = [];
  let routingPresets: ProxyRoutingPreset[] = [];
  let presetName = '';
  let presetCountry = '';
  let presetFallback: ProxyRoutingFallback = 'strict';
  let presetRandomByCountry = true;
  let testingId = '';
  let gatewayStats: LocalProxyGatewayStats = {
    activeEndpoints: 0,
    activeConnections: 0,
    totalConnections: 0,
    bytesRelayed: 0,
    multiplexed: true,
    endpointCreations: 0,
    endpointReuses: 0,
    authFailures: 0,
    upstreamFailures: 0,
  };

  $: countrySummary = countryStats.length;

  onMount(() => {
    refresh();
  });

  let loadError = '';

  export async function refresh() {
    try {
      loadError = '';
      const [list, stats, presets, gateway] = await Promise.all([
        ListProxies(),
        ListProxyCountryStats(),
        ListProxyRoutingPresets(),
        GetLocalProxyGatewayStats(),
      ]);
      proxies.set(list || []);
      countryStats = (stats || []) as ProxyCountryStats[];
      routingPresets = (presets || []) as ProxyRoutingPreset[];
      gatewayStats = (gateway || gatewayStats) as LocalProxyGatewayStats;
    } catch (err: any) {
      loadError = `Failed to load proxies: ${err?.message || err}`;
    }
  }

  async function savePreset() {
    if (!presetName.trim()) return;
    try {
      loadError = '';
      await CreateProxyRoutingPreset(presetName.trim(), presetCountry.trim().toUpperCase(), presetFallback, presetRandomByCountry);
      presetName = '';
      presetCountry = '';
      presetFallback = 'strict';
      presetRandomByCountry = true;
      await refresh();
    } catch (err: any) {
      loadError = `Failed to save preset: ${err?.message || err}`;
    }
  }

  async function removePreset(id: string) {
    try {
      loadError = '';
      await DeleteProxyRoutingPreset(id);
      await refresh();
    } catch (err: any) {
      loadError = `Failed to delete preset: ${err?.message || err}`;
    }
  }

  async function addProxy() {
    if (!server) return;
    adding = true;
    try {
      errorMessage = '';
      if (maxRequestsPerMinute > 0) {
        await AddProxyWithRateLimit(server, protocol, username, password, geo.trim().toUpperCase(), maxRequestsPerMinute);
      } else {
        await AddProxy(server, protocol, username, password, geo.trim().toUpperCase());
      }
      server = '';
      username = '';
      password = '';
      geo = '';
      maxRequestsPerMinute = 0;
      await refresh();
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      adding = false;
    }
  }

  async function importBulkProxies() {
    if (!bulkLines.trim()) return;
    bulkImporting = true;
    try {
      errorMessage = '';
      const created = await bulkImportProxyText(bulkLines, protocol, geo.trim().toUpperCase());
      healthMessage = `Imported ${created.length} proxies (supports JSON, CSV, host:port:user:pass, URLs)`;
      bulkLines = '';
      await refresh();
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      bulkImporting = false;
    }
  }

  async function testOneProxy(id: string) {
    testingId = id;
    try {
      errorMessage = '';
      const res = await testSingleProxy(id);
      healthMessage = res.ok
        ? `${res.sampleProxy}: ${res.message}`
        : `${res.sampleProxy}: failed — ${res.error || 'unreachable'}`;
      await refresh();
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      testingId = '';
    }
  }

  async function checkAllHealth() {
    checkingHealth = true;
    try {
      errorMessage = '';
      const summary = await CheckProxiesHealth();
      healthMessage = `Health check complete: ${summary.healthy}/${summary.total} healthy (${summary.unhealthy} unhealthy)`;
      await refresh();
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      checkingHealth = false;
    }
  }

  async function removeProxy(id: string) {
    if (!confirm('Delete this proxy?')) return;
    try {
      loadError = '';
      await DeleteProxy(id);
      await refresh();
    } catch (err: any) {
      loadError = `Failed to delete proxy: ${err?.message || err}`;
    }
  }

  function statusColor(status: string): string {
    if (status === 'healthy') return 'var(--success)';
    if (status === 'unhealthy') return 'var(--danger)';
    return 'var(--text-muted)';
  }
</script>

<div class="proxy-panel">
  <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:12px;gap:12px;">
    <h3 style="margin:0;">Proxy Pool ({$proxies.length})</h3>
    <button type="button" class="btn-primary btn-sm" on:click={() => activeTab.set('settings')}>
      1-Click Add 150+ Providers →
    </button>
  </div>
  {#if loadError}
    <div class="error-text">{loadError}</div>
  {/if}

  <div class="country-summary">
    <div class="country-summary-header">Local Multiplexed Gateway {gatewayStats.multiplexed ? '· Single-Socket' : ''}</div>
    <div class="country-summary-grid">
      <div class="country-chip">endpoints {gatewayStats.activeEndpoints}</div>
      <div class="country-chip">conns {gatewayStats.activeConnections || 0}/{gatewayStats.totalConnections || 0}</div>
      <div class="country-chip">created {gatewayStats.endpointCreations}</div>
      <div class="country-chip">reused {gatewayStats.endpointReuses}</div>
      <div class="country-chip">auth failures {gatewayStats.authFailures}</div>
      <div class="country-chip">upstream failures {gatewayStats.upstreamFailures}</div>
    </div>
    {#if gatewayStats.lastError}
      <div class="summary-hint">Last error: {gatewayStats.lastError}</div>
    {/if}
  </div>

  <div class="country-summary">
    <div class="country-summary-header">Routing Presets</div>
    <div class="form-row">
      <input bind:value={presetName} placeholder="Preset name" />
      <input bind:value={presetCountry} placeholder="Country" style="max-width:90px" />
    </div>
    <div class="form-row mt-2">
      <select bind:value={presetFallback}>
        <option value="strict">Strict country only</option>
        <option value="any_healthy">Fallback to any healthy proxy</option>
        <option value="direct">Fallback to direct connection</option>
      </select>
      <label class="checkbox"><input type="checkbox" bind:checked={presetRandomByCountry} /> Random by country</label>
      <button class="btn-primary btn-sm" on:click={savePreset} disabled={!presetName.trim()}>Save Preset</button>
    </div>
    {#if routingPresets.length}
      <div class="country-summary-grid" style="margin-top:8px">
        {#each routingPresets as preset}
          <div class="country-chip">{preset.name} · {preset.country || 'ANY'} · {preset.fallback || 'strict'} <button class="btn-danger btn-sm" on:click={() => removePreset(preset.id)}>x</button></div>
        {/each}
      </div>
    {:else}
      <div class="summary-hint">No routing presets yet. Create one to reuse proxy routing rules.</div>
    {/if}
  </div>

  {#if countryStats.length}
    <div class="country-summary">
      <div class="country-summary-header">Country Pools ({countrySummary})</div>
      <div class="country-summary-grid">
        {#each countryStats as stat}
          <div class="country-chip">{stat.country}: {stat.healthy}/{stat.total} healthy · {stat.activeReservations} reserved · {stat.fallbackAssignments} fallbacks · {stat.activeLocalEndpoints} local</div>
        {/each}
      </div>
      <div class="summary-hint">Tasks can use random healthy proxies by country by leaving the proxy server blank and setting the country code in task configuration.</div>
    </div>
  {/if}

  <div class="country-summary" style="display:flex;justify-content:space-between;align-items:center;gap:12px;">
    <div>
      <strong>Health &amp; Capacity</strong>
      {#if healthMessage}
        <div class="summary-hint">{healthMessage}</div>
      {/if}
    </div>
    <button class="btn-secondary btn-sm" on:click={checkAllHealth} disabled={checkingHealth}>
      {checkingHealth ? 'Checking...' : 'Check Health Now'}
    </button>
  </div>

  <div class="add-proxy">
    <div class="form-row">
      <input bind:value={server} placeholder="host:port" />
      <select bind:value={protocol}>
        <option value="http">HTTP</option>
        <option value="https">HTTPS</option>
        <option value="socks5">SOCKS5</option>
        <option value="socks5h">SOCKS5H</option>
      </select>
      <input bind:value={geo} placeholder="Geo" style="width: 60px" />
    </div>
    <div class="form-row mt-2">
      <input bind:value={username} placeholder="Username" />
      <input type="password" bind:value={password} placeholder="Password" />
      <input type="number" min="0" bind:value={maxRequestsPerMinute} placeholder="Req/min" style="width: 100px" />
      <button class="btn-primary btn-sm" on:click={addProxy} disabled={!server || adding}>{adding ? "..." : "Add"}</button>
    </div>
    <div style="margin-top:10px;">
      <textarea bind:value={bulkLines} rows="3" placeholder="Smart bulk import (auto-detects JSON, CSV, host:port:user:pass, user:pass@host:port, socks5://...):&#10;1.2.3.4:8080:user:pass&#10;socks5://user:pass@1.2.3.4:1080|US" style="width:100%"></textarea>
      <div style="display:flex;justify-content:flex-end;margin-top:6px;">
        <button class="btn-secondary btn-sm" on:click={importBulkProxies} disabled={!bulkLines.trim() || bulkImporting}>
          {bulkImporting ? 'Importing...' : 'Bulk Import Proxies'}
        </button>
      </div>
    </div>
    {#if errorMessage}
      <div class="error-text">{errorMessage}</div>
    {/if}
  </div>

  <div class="proxy-list">
    {#each $proxies as proxy (proxy.id)}
      <div class="proxy-item">
        <div class="proxy-info">
          <span class="proxy-server font-mono">{proxy.server}</span>
          <span class="proxy-meta">
            <span style="color: {statusColor(proxy.status)}">{proxy.status}</span>
            {#if proxy.providerName}| {proxy.providerName}{/if}
            {#if proxy.proxyType}| {proxy.proxyType}{/if}
            {#if proxy.geo}| {proxy.geo}{/if}
            {#if proxy.exitIp}| IP {proxy.exitIp}{/if}
            {#if proxy.activeReservations}| leased {proxy.activeReservations}x{/if}
            | {proxy.latency}ms
            | {(proxy.successRate * 100).toFixed(0)}% success
            | used {proxy.totalUsed}x
            {#if proxy.maxRequestsPerMinute}
              | limit {proxy.maxRequestsPerMinute}/min
            {/if}
            {#if proxy.localEndpointOn}
              | local {proxy.localEndpoint} ({proxy.activeLocalUsers || 0} active){proxy.localAuthEnabled ? ' auth' : ''}
            {/if}
          </span>
        </div>
        <div style="display:flex;gap:6px;">
          <button class="btn-secondary btn-sm" on:click={() => testOneProxy(proxy.id)} disabled={testingId === proxy.id}>
            {testingId === proxy.id ? '...' : 'Test'}
          </button>
          <button class="btn-danger btn-sm" on:click={() => removeProxy(proxy.id)}>Del</button>
        </div>
      </div>
    {:else}
      <p class="text-muted" style="text-align: center; padding: 20px;">
        No proxies configured. Add proxies above.
      </p>
    {/each}
  </div>
</div>

<style>
  .proxy-panel {
    padding: 16px;
  }
  .proxy-panel h3 {
    font-size: 16px;
    margin-bottom: 12px;
  }
  .country-summary {
    background: var(--bg-secondary);
    padding: 12px;
    border-radius: var(--radius);
    border: 1px solid var(--border);
    margin-bottom: 16px;
  }
  .country-summary-header {
    font-size: 13px;
    font-weight: 600;
    margin-bottom: 8px;
  }
  .country-summary-grid {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    margin-bottom: 6px;
  }
  .country-chip {
    font-size: 11px;
    padding: 4px 8px;
    background: var(--bg-primary);
    border: 1px solid var(--border);
    border-radius: 999px;
  }
  .summary-hint {
    font-size: 11px;
    color: var(--text-muted);
  }
  .add-proxy {
    background: var(--bg-secondary);
    padding: 12px;
    border-radius: var(--radius);
    border: 1px solid var(--border);
    margin-bottom: 16px;
  }
  .form-row {
    display: flex;
    gap: 8px;
  }
  .form-row input, .form-row select {
    flex: 1;
  }
  .proxy-list {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }
  .proxy-item {
    display: flex;
    justify-content: space-between;
    align-items: center;
    padding: 8px 12px;
    background: var(--bg-secondary);
    border: 1px solid var(--border);
    border-radius: var(--radius);
  }
  .proxy-server {
    font-size: 13px;
  }
  .proxy-meta {
    font-size: 11px;
    color: var(--text-muted);
    margin-left: 8px;
  }
  .error-text {
    color: var(--danger, #ef4444);
    font-size: 12px;
    margin-top: 8px;
  }
</style>
