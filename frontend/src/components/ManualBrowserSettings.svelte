<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import {
    ClearBrowserHistory,
    CreateBrowserProfile,
    DeleteBrowserHistoryEntry,
    DeleteBrowserProfile,
    ExportBrowserHistoryDialog,
    GetBrowserHistory,
    GetBrowserProfileSeedConfig,
    GetManualBrowserStatus,
    ImportBrowserHistoryDialog,
    LaunchManualBrowser,
    ListBrowserProfiles,
    ListProxies,
    SetDefaultBrowserProfile,
    StopManualBrowser,
    UpdateBrowserProfileSeedConfig,
  } from '../../wailsjs/go/main/App';
  import { main, models } from '../../wailsjs/go/models';
  import { proxies } from '../lib/store';
  import type {
    BrowserHistoryList,
    BrowserProfile,
    BrowserProfileSeedConfig,
    ManualBrowserStatus,
  } from '../lib/types';

  let profiles: BrowserProfile[] = [];
  let selectedProfileId = 'default';
  let seedConfig: BrowserProfileSeedConfig = {
    seedIsolatedHistory: true,
    seedFullProfile: false,
    defaultBrowserProfile: 'default',
  };
  let manualStatus: ManualBrowserStatus = { running: false };
  let historyList: BrowserHistoryList = {
    profileId: 'default',
    profileName: 'Default',
    entries: [],
    total: 0,
  };

  let newProfileName = '';
  let startUrl = 'https://www.google.com';
  let selectedProxyId = '';
  let manualProxyServer = '';
  let searchQuery = '';
  let importMode: 'merge' | 'replace' = 'merge';
  let applyHistory = true;
  let applyFullProfile = true;

  let loading = false;
  let savingConfig = false;
  let launching = false;
  let stopping = false;
  let exporting = false;
  let importing = false;
  let creatingProfile = false;
  let confirmDeleteProfile = false;
  let confirmClearHistory = false;
  let errorMessage = '';
  let statusMessage = '';
  let pollTimer: ReturnType<typeof setInterval> | null = null;

  $: selectedProfile = profiles.find((p) => p.id === selectedProfileId) || null;

  function clearFeedback() {
    errorMessage = '';
    statusMessage = '';
  }

  function formatBytes(bytes: number): string {
    if (!bytes || bytes <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB'];
    let val = bytes;
    let idx = 0;
    while (val >= 1024 && idx < units.length - 1) {
      val /= 1024;
      idx += 1;
    }
    return `${val >= 10 || idx === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[idx]}`;
  }

  function formatDate(iso: string): string {
    if (!iso) return '—';
    const dt = new Date(iso);
    if (Number.isNaN(dt.getTime())) return iso;
    return dt.toLocaleString();
  }

  function stopPolling() {
    if (pollTimer) {
      clearInterval(pollTimer);
      pollTimer = null;
    }
  }

  function ensurePolling() {
    if (manualStatus.running && !pollTimer) {
      pollTimer = setInterval(async () => {
        try {
          const next = await GetManualBrowserStatus();
          const wasRunning = manualStatus.running;
          manualStatus = next || { running: false };
          if (wasRunning && !manualStatus.running) {
            stopPolling();
            await refreshProfilesAndHistory();
            statusMessage = 'Manual browser session closed and saved to profile.';
          }
        } catch {
          stopPolling();
        }
      }, 2000);
    } else if (!manualStatus.running) {
      stopPolling();
    }
  }

  async function refreshProfiles() {
    const list = (await ListBrowserProfiles()) || [];
    profiles = list;
    if (!profiles.some((p) => p.id === selectedProfileId)) {
      const def = profiles.find((p) => p.isDefault) || profiles[0];
      selectedProfileId = def ? def.id : 'default';
    }
  }

  async function refreshHistory() {
    if (!selectedProfileId) return;
    const res = await GetBrowserHistory(selectedProfileId, searchQuery.trim(), 200);
    historyList = res || {
      profileId: selectedProfileId,
      profileName: selectedProfile?.name || selectedProfileId,
      entries: [],
      total: 0,
    };
  }

  async function refreshProfilesAndHistory() {
    await refreshProfiles();
    await refreshHistory();
  }

  async function loadAll() {
    loading = true;
    clearFeedback();
    try {
      const [cfg, status] = await Promise.all([
        GetBrowserProfileSeedConfig(),
        GetManualBrowserStatus(),
      ]);
      if (cfg) {
        seedConfig = { ...cfg };
      }
      manualStatus = status || { running: false };
      if ($proxies.length === 0) {
        try {
          const proxyList = await ListProxies();
          proxies.set(proxyList || []);
        } catch {
          // Optional if proxy table is empty or still starting
        }
      }
      await refreshProfiles();
      if (seedConfig.defaultBrowserProfile && profiles.some((p) => p.id === seedConfig.defaultBrowserProfile)) {
        selectedProfileId = seedConfig.defaultBrowserProfile;
      }
      await refreshHistory();
      ensurePolling();
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      loading = false;
    }
  }

  async function handleProfileSelect() {
    confirmDeleteProfile = false;
    confirmClearHistory = false;
    clearFeedback();
    try {
      await refreshHistory();
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    }
  }

  async function saveSeedConfig() {
    savingConfig = true;
    clearFeedback();
    try {
      const saved = await UpdateBrowserProfileSeedConfig(
        main.BrowserProfileSeedConfig.createFrom(seedConfig)
      );
      seedConfig = { ...saved };
      await refreshProfiles();
      statusMessage = 'Saved default isolated Chrome history seeding settings.';
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      savingConfig = false;
    }
  }

  async function createProfile() {
    const trimmed = newProfileName.trim();
    if (!trimmed) return;
    creatingProfile = true;
    clearFeedback();
    try {
      const created = await CreateBrowserProfile(trimmed);
      newProfileName = '';
      await refreshProfiles();
      selectedProfileId = created.id;
      await refreshHistory();
      statusMessage = `Created manual browser profile "${created.name}".`;
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      creatingProfile = false;
    }
  }

  async function setAsDefault() {
    if (!selectedProfileId) return;
    clearFeedback();
    try {
      await SetDefaultBrowserProfile(selectedProfileId);
      seedConfig = { ...seedConfig, defaultBrowserProfile: selectedProfileId };
      await refreshProfiles();
      statusMessage = `Default browser profile set to "${selectedProfile?.name || selectedProfileId}".`;
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    }
  }

  async function deleteSelectedProfile() {
    if (!selectedProfileId || selectedProfileId === 'default') return;
    if (!confirmDeleteProfile) {
      confirmDeleteProfile = true;
      return;
    }
    confirmDeleteProfile = false;
    clearFeedback();
    try {
      await DeleteBrowserProfile(selectedProfileId);
      statusMessage = `Deleted profile "${selectedProfile?.name || selectedProfileId}".`;
      selectedProfileId = 'default';
      await refreshProfilesAndHistory();
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    }
  }

  function buildLaunchProxy(): models.ProxyConfig | undefined {
    const manual = manualProxyServer.trim();
    if (manual) {
      return models.ProxyConfig.createFrom({ server: manual, protocol: 'http' });
    }
    if (!selectedProxyId) {
      return undefined;
    }
    const found = $proxies.find((p) => p.id === selectedProxyId);
    if (!found) {
      return undefined;
    }
    const server = found.localEndpointOn && found.localEndpoint ? found.localEndpoint : found.server;
    const protocol = found.localEndpointOn && found.localEndpoint ? 'http' : (found.protocol || 'http');
    return models.ProxyConfig.createFrom({
      server,
      protocol,
      geo: found.geo || '',
    });
  }

  async function launchManual() {
    launching = true;
    clearFeedback();
    try {
      const proxy = buildLaunchProxy();
      const input = models.ManualBrowserLaunchInput.createFrom({
        profileId: selectedProfileId,
        startUrl: startUrl.trim(),
        proxy,
      });
      manualStatus = await LaunchManualBrowser(input);
      ensurePolling();
      await refreshProfiles();
      statusMessage = `Manual Chrome launched on profile "${manualStatus.profileName || selectedProfileId}".`;
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      launching = false;
    }
  }

  async function stopManual() {
    stopping = true;
    clearFeedback();
    try {
      await StopManualBrowser();
      manualStatus = await GetManualBrowserStatus();
      ensurePolling();
      await refreshProfilesAndHistory();
      statusMessage = 'Manual Chrome stopped; history, cookies, and storage saved.';
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      stopping = false;
    }
  }

  async function exportHistory(format: 'json' | 'zip') {
    exporting = true;
    clearFeedback();
    try {
      const savedPath = await ExportBrowserHistoryDialog(selectedProfileId, format);
      if (savedPath) {
        statusMessage = `Exported ${format.toUpperCase()} to ${savedPath}`;
      }
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      exporting = false;
    }
  }

  async function importHistory() {
    importing = true;
    clearFeedback();
    try {
      const res = await ImportBrowserHistoryDialog(
        selectedProfileId,
        importMode,
        applyHistory,
        applyFullProfile
      );
      if (!res) {
        return;
      }
      await refreshProfilesAndHistory();
      statusMessage = `Imported ${res.importedEntries} URL(s) and ${res.importedCookies} cookie(s) [${res.format}, ${res.mode}]${res.appliedFullProfile ? ' + full profile' : ''}.`;
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      importing = false;
    }
  }

  async function removeHistoryEntry(url: string) {
    clearFeedback();
    try {
      await DeleteBrowserHistoryEntry(selectedProfileId, url);
      await refreshProfilesAndHistory();
      statusMessage = `Removed history entry: ${url}`;
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    }
  }

  async function clearAllHistory() {
    if (!confirmClearHistory) {
      confirmClearHistory = true;
      return;
    }
    confirmClearHistory = false;
    clearFeedback();
    try {
      await ClearBrowserHistory(selectedProfileId);
      await refreshProfilesAndHistory();
      statusMessage = `Cleared saved history and cookies for "${selectedProfile?.name || selectedProfileId}".`;
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    }
  }

  onMount(loadAll);
  onDestroy(stopPolling);
</script>

<div class="browser-settings-panel">
  <div class="panel-header">
    <div>
      <h3>Manual Browser &amp; Portable History</h3>
      <p class="hint">
        Browse manually to build real Chrome history, export/import it anytime (JSON, Takeout, CSV, or full ZIP), and seed isolated task browsers by default.
      </p>
    </div>
    <button class="btn-secondary btn-sm" type="button" on:click={loadAll} disabled={loading}>
      {loading ? 'Refreshing...' : 'Refresh'}
    </button>
  </div>

  {#if errorMessage}<div class="error-text">{errorMessage}</div>{/if}
  {#if statusMessage}<div class="success-text">{statusMessage}</div>{/if}

  <div class="settings-sections">
    <section class="config-card">
      <div class="section-title">Default Seeding for Isolated Chrome Processes</div>
      <div class="toggles">
        <label class="checkbox">
          <input type="checkbox" bind:checked={seedConfig.seedIsolatedHistory} />
          Seed manual &amp; imported history + cookies/storage by default into every isolated Chrome process
        </label>
        <label class="checkbox">
          <input type="checkbox" bind:checked={seedConfig.seedFullProfile} />
          Also clone full Chrome profile folder when a ZIP snapshot is present (extensions, preferences, cache)
        </label>
      </div>
      <div class="form-row">
        <div class="form-group">
          <label for="default-browser-profile">Default Profile for Isolated Tasks</label>
          <select id="default-browser-profile" bind:value={seedConfig.defaultBrowserProfile}>
            {#each profiles as p}
              <option value={p.id}>{p.name} ({p.entryCount} URLs)</option>
            {/each}
          </select>
        </div>
        <div class="form-actions">
          <button class="btn-primary btn-sm" type="button" on:click={saveSeedConfig} disabled={savingConfig}>
            {savingConfig ? 'Saving...' : 'Save Seeding Defaults'}
          </button>
        </div>
      </div>
    </section>

    <section class="config-card">
      <div class="section-title">Browser Profile &amp; Manual Chrome Session</div>

      <div class="profile-bar">
        <div class="form-group flex-1">
          <label for="active-browser-profile">Manage Profile</label>
          <select id="active-browser-profile" bind:value={selectedProfileId} on:change={handleProfileSelect}>
            {#each profiles as p}
              <option value={p.id}>
                {p.name}{p.isDefault ? ' [default]' : ''} — {p.entryCount} history URLs, {p.cookieCount} cookies
              </option>
            {/each}
          </select>
        </div>
        <button
          class="btn-secondary btn-sm"
          type="button"
          on:click={setAsDefault}
          disabled={!selectedProfile || selectedProfile.isDefault}
        >
          Set Default
        </button>
        <button
          class="btn-danger btn-sm"
          type="button"
          on:click={deleteSelectedProfile}
          disabled={!selectedProfile || selectedProfile.id === 'default' || selectedProfile.manualOpen}
        >
          {confirmDeleteProfile ? 'Confirm Delete' : 'Delete Profile'}
        </button>
      </div>

      <div class="profile-bar mt-2">
        <input
          type="text"
          bind:value={newProfileName}
          placeholder="New profile name (e.g. warmup-us)"
          aria-label="New profile name"
          class="flex-1"
        />
        <button
          class="btn-secondary btn-sm"
          type="button"
          on:click={createProfile}
          disabled={creatingProfile || !newProfileName.trim()}
        >
          {creatingProfile ? 'Creating...' : 'Create Profile'}
        </button>
      </div>

      {#if selectedProfile}
        <div class="profile-meta">
          <span class="meta-pill">{selectedProfile.entryCount} URLs</span>
          <span class="meta-pill">{selectedProfile.cookieCount} cookies</span>
          <span class="meta-pill">{formatBytes(selectedProfile.sizeBytes)}</span>
          {#if selectedProfile.hasStorage}
            <span class="meta-pill meta-ok">Origin storage</span>
          {/if}
          {#if selectedProfile.hasFullSnapshot}
            <span class="meta-pill meta-accent">Full profile ZIP/dir</span>
          {/if}
          {#if selectedProfile.manualOpen}
            <span class="meta-pill meta-live">Manual PID {selectedProfile.manualPid || ''}</span>
          {/if}
        </div>
      {/if}

      <div class="launch-grid">
        <div class="form-group">
          <label for="manual-start-url">Start URL (optional)</label>
          <input
            id="manual-start-url"
            type="text"
            bind:value={startUrl}
            placeholder="https://example.com"
          />
        </div>
        <div class="form-group">
          <label for="manual-proxy-select">Saved Proxy (optional)</label>
          <select id="manual-proxy-select" bind:value={selectedProxyId}>
            <option value="">Direct (No Proxy)</option>
            {#each $proxies as p}
              <option value={p.id}>
                {p.server}{p.geo ? ` (${p.geo})` : ''} [{p.protocol}]
              </option>
            {/each}
          </select>
        </div>
        <div class="form-group">
          <label for="manual-proxy-override">Or Custom Proxy host:port</label>
          <input
            id="manual-proxy-override"
            type="text"
            bind:value={manualProxyServer}
            placeholder="127.0.0.1:8888"
          />
        </div>
      </div>

      <div class="launch-actions">
        <button
          class="btn-primary btn-sm"
          type="button"
          on:click={launchManual}
          disabled={launching || manualStatus.running}
        >
          {launching ? 'Launching...' : 'Launch Manual Chrome'}
        </button>
        <button
          class="btn-danger btn-sm"
          type="button"
          on:click={stopManual}
          disabled={stopping || !manualStatus.running}
        >
          {stopping ? 'Saving & Stopping...' : 'Stop & Save History'}
        </button>
      </div>

      {#if manualStatus.running}
        <div class="live-banner">
          <span>
            Live Chrome open on <strong>{manualStatus.profileName || manualStatus.profileId}</strong>
            {#if manualStatus.pid}(PID {manualStatus.pid}){/if}
            {#if manualStatus.proxyServer} · Proxy: {manualStatus.proxyServer}{/if}
          </span>
          <span class="hint">Browse manually; close Chrome or click Stop &amp; Save History to capture history &amp; cookies.</span>
        </div>
      {/if}
    </section>

    <section class="config-card">
      <div class="section-title">Portable Export &amp; Import</div>
      <div class="io-grid">
        <div class="io-box">
          <div class="io-label">Export Selected Profile</div>
          <div class="button-group">
            <button
              class="btn-secondary btn-sm"
              type="button"
              on:click={() => exportHistory('json')}
              disabled={exporting}
            >
              Export History &amp; Storage (.json)
            </button>
            <button
              class="btn-secondary btn-sm"
              type="button"
              on:click={() => exportHistory('zip')}
              disabled={exporting}
            >
              Export Full Profile Snapshot (.zip)
            </button>
          </div>
        </div>

        <div class="io-box">
          <div class="io-label">Import History or Profile (JSON / Chrome Takeout / CSV / ZIP)</div>
          <div class="import-controls">
            <select bind:value={importMode} aria-label="Import conflict mode">
              <option value="merge">Merge with existing</option>
              <option value="replace">Replace profile data</option>
            </select>
            <label class="checkbox-inline">
              <input type="checkbox" bind:checked={applyHistory} />
              Apply history &amp; storage
            </label>
            <label class="checkbox-inline">
              <input type="checkbox" bind:checked={applyFullProfile} />
              Apply full profile (.zip)
            </label>
            <button
              class="btn-primary btn-sm"
              type="button"
              on:click={importHistory}
              disabled={importing || (!applyHistory && !applyFullProfile)}
            >
              {importing ? 'Importing...' : 'Import File...'}
            </button>
          </div>
        </div>
      </div>
    </section>

    <section class="config-card">
      <div class="history-header">
        <div>
          <div class="section-title">Saved History Preview ({historyList.total})</div>
          <span class="hint">URLs stored in profile "{selectedProfile?.name || selectedProfileId}".</span>
        </div>
        <div class="history-toolbar">
          <input
            type="text"
            bind:value={searchQuery}
            placeholder="Filter by URL or title..."
            on:keydown={(e) => e.key === 'Enter' && refreshHistory()}
          />
          <button class="btn-secondary btn-sm" type="button" on:click={refreshHistory}>Search</button>
          <button
            class="btn-danger btn-sm"
            type="button"
            on:click={clearAllHistory}
            disabled={historyList.total === 0}
          >
            {confirmClearHistory ? 'Confirm Clear All' : 'Clear All'}
          </button>
        </div>
      </div>

      {#if historyList.entries.length === 0}
        <div class="empty-history">
          No history entries saved yet. Launch Manual Chrome to browse or import a JSON / Takeout / CSV / ZIP file.
        </div>
      {:else}
        <div class="history-table-wrap">
          <table>
            <thead>
              <tr>
                <th>Title &amp; URL</th>
                <th>Visits</th>
                <th>Source</th>
                <th>Last Visit</th>
                <th>Action</th>
              </tr>
            </thead>
            <tbody>
              {#each historyList.entries as entry (entry.url)}
                <tr>
                  <td class="url-col">
                    <div class="entry-title truncate">{entry.title || 'Untitled'}</div>
                    <div class="entry-url font-mono truncate" title={entry.url}>{entry.url}</div>
                  </td>
                  <td>{entry.visitCount}</td>
                  <td><span class="source-tag">{entry.source || 'manual'}</span></td>
                  <td class="text-sm text-muted">{formatDate(entry.lastVisitAt)}</td>
                  <td>
                    <button
                      class="btn-secondary btn-sm"
                      type="button"
                      on:click={() => removeHistoryEntry(entry.url)}
                    >
                      Remove
                    </button>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  </div>
</div>

<style>
  .browser-settings-panel {
    padding: 16px;
    width: 100%;
    max-width: 1120px;
  }
  .panel-header {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    gap: 12px;
    margin-bottom: 12px;
  }
  h3 {
    font-size: 16px;
    margin: 0 0 4px;
  }
  .hint {
    font-size: 12px;
    color: var(--text-muted);
  }
  .settings-sections {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }
  .config-card {
    background: var(--bg-secondary);
    padding: 14px;
    border-radius: var(--radius);
    border: 1px solid var(--border);
  }
  .section-title {
    font-size: 13px;
    font-weight: 700;
    color: var(--text-primary);
    margin-bottom: 10px;
  }
  .toggles {
    display: flex;
    flex-direction: column;
    gap: 8px;
    margin-bottom: 12px;
  }
  .checkbox,
  .checkbox-inline {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 12px;
    color: var(--text-secondary);
    cursor: pointer;
  }
  .form-row {
    display: flex;
    align-items: flex-end;
    gap: 12px;
    flex-wrap: wrap;
  }
  .form-group {
    display: flex;
    flex-direction: column;
    gap: 4px;
    min-width: 200px;
  }
  .form-group label {
    font-size: 12px;
    font-weight: 600;
    color: var(--text-muted);
  }
  .form-group select,
  .form-group input {
    width: 100%;
  }
  .profile-bar {
    display: flex;
    align-items: flex-end;
    gap: 8px;
    flex-wrap: wrap;
  }
  .profile-meta {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    margin-top: 10px;
  }
  .meta-pill {
    padding: 3px 9px;
    border-radius: 999px;
    font-size: 11px;
    background: rgba(148, 163, 184, 0.14);
    color: var(--text-secondary);
  }
  .meta-ok {
    background: rgba(16, 185, 129, 0.18);
    color: #a7f3d0;
  }
  .meta-accent {
    background: rgba(59, 130, 246, 0.2);
    color: #bfdbfe;
  }
  .meta-live {
    background: rgba(245, 158, 11, 0.22);
    color: #fde68a;
  }
  .launch-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
    gap: 10px;
    margin-top: 12px;
  }
  .launch-actions {
    display: flex;
    gap: 8px;
    margin-top: 12px;
    flex-wrap: wrap;
  }
  .live-banner {
    margin-top: 10px;
    padding: 10px 12px;
    border-radius: 10px;
    background: rgba(16, 185, 129, 0.12);
    border: 1px solid rgba(16, 185, 129, 0.3);
    display: flex;
    flex-direction: column;
    gap: 3px;
    font-size: 12px;
  }
  .io-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
    gap: 12px;
  }
  .io-box {
    background: var(--surface-soft);
    border: 1px solid var(--border);
    border-radius: 10px;
    padding: 10px;
  }
  .io-label {
    font-size: 12px;
    font-weight: 600;
    color: var(--text-muted);
    margin-bottom: 8px;
  }
  .button-group,
  .import-controls {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    align-items: center;
  }
  .history-header {
    display: flex;
    justify-content: space-between;
    align-items: flex-end;
    gap: 12px;
    flex-wrap: wrap;
    margin-bottom: 10px;
  }
  .history-toolbar {
    display: flex;
    gap: 8px;
    flex-wrap: wrap;
    align-items: center;
  }
  .history-table-wrap {
    max-height: 290px;
    overflow-y: auto;
    border: 1px solid var(--border);
    border-radius: 10px;
  }
  .url-col {
    max-width: 420px;
  }
  .entry-title {
    font-weight: 600;
    font-size: 12px;
  }
  .entry-url {
    font-size: 11px;
    color: var(--text-muted);
  }
  .source-tag {
    padding: 2px 7px;
    border-radius: 999px;
    font-size: 11px;
    background: rgba(59, 130, 246, 0.14);
    color: #bfdbfe;
  }
  .empty-history {
    padding: 18px;
    text-align: center;
    font-size: 12px;
    color: var(--text-muted);
    border: 1px dashed var(--border);
    border-radius: 10px;
  }
  .error-text {
    color: var(--danger, #ef4444);
    font-size: 12px;
    margin-bottom: 8px;
  }
  .success-text {
    color: var(--success, #10b981);
    font-size: 12px;
    margin-bottom: 8px;
  }
</style>
