<script lang="ts">
  import { onMount } from 'svelte';
  import { GetRuntimeConfig, UpdateRuntimeConfig } from '../../wailsjs/go/main/App';
  import { main } from '../../wailsjs/go/models';

  let queueConcurrency = 200;
  let proxyConcurrency = 80;
  let browserPoolSize = 100;
  let browserMaxTabs = 1;
  let processPerTask = true;
  let uniqueProxyPerProcess = false;
  let saving = false;
  let statusMessage = '';
  let errorMessage = '';

  onMount(loadConfig);

  async function loadConfig() {
    try {
      const cfg = await GetRuntimeConfig();
      queueConcurrency = cfg.queueConcurrency;
      proxyConcurrency = cfg.proxyConcurrency;
      browserPoolSize = cfg.browserPoolSize;
      browserMaxTabs = cfg.browserMaxTabs;
      processPerTask = cfg.processPerTask;
      uniqueProxyPerProcess = cfg.uniqueProxyPerProcess;
      errorMessage = '';
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    }
  }

  function applyTwentyBrowserPreset() {
    queueConcurrency = 20;
    proxyConcurrency = 20;
    browserPoolSize = 20;
    browserMaxTabs = 1;
    processPerTask = true;
    uniqueProxyPerProcess = true;
  }

  async function save() {
    saving = true;
    statusMessage = '';
    errorMessage = '';
    try {
      const updated = await UpdateRuntimeConfig(main.RuntimeConfig.createFrom({
        queueConcurrency,
        proxyConcurrency,
        browserPoolSize,
        browserMaxTabs,
        processPerTask,
        uniqueProxyPerProcess,
      }));
      queueConcurrency = updated.queueConcurrency;
      proxyConcurrency = updated.proxyConcurrency;
      browserPoolSize = updated.browserPoolSize;
      browserMaxTabs = updated.browserMaxTabs;
      processPerTask = updated.processPerTask;
      uniqueProxyPerProcess = updated.uniqueProxyPerProcess;
      statusMessage = 'Runtime configuration applied live';
    } catch (err: any) {
      errorMessage = err?.message || String(err);
    } finally {
      saving = false;
    }
  }
</script>

<div class="runtime-panel">
  <div class="panel-header">
    <div>
      <h3>Parallel CDP &amp; Proxy Runtime</h3>
      <p class="hint">Control isolated Chrome OS processes and strict unique-proxy leasing live.</p>
    </div>
    <button class="btn-secondary btn-sm" type="button" on:click={applyTwentyBrowserPreset}>
      20 Browsers &times; 20 Unique Proxies Preset
    </button>
  </div>

  {#if errorMessage}<div class="error-text">{errorMessage}</div>{/if}
  {#if statusMessage}<div class="success-text">{statusMessage}</div>{/if}

  <div class="config-form">
    <div class="form-row">
      <div class="form-group">
        <label for="rt-queue-conc">Queue Concurrency</label>
        <input id="rt-queue-conc" type="number" min="1" max="500" bind:value={queueConcurrency} />
      </div>
      <div class="form-group">
        <label for="rt-proxy-conc">Proxy Concurrency</label>
        <input id="rt-proxy-conc" type="number" min="1" max="500" bind:value={proxyConcurrency} />
      </div>
    </div>
    <div class="form-row">
      <div class="form-group">
        <label for="rt-pool-size">Browser Pool Size</label>
        <input id="rt-pool-size" type="number" min="1" max="200" bind:value={browserPoolSize} />
      </div>
      <div class="form-group">
        <label for="rt-max-tabs">Max Tabs Per Chrome</label>
        <input id="rt-max-tabs" type="number" min="1" max="100" bind:value={browserMaxTabs} />
      </div>
    </div>
    <div class="toggles">
      <label class="checkbox">
        <input type="checkbox" bind:checked={processPerTask} />
        1 isolated Chromium OS process per task
      </label>
      <label class="checkbox">
        <input type="checkbox" bind:checked={uniqueProxyPerProcess} />
        Enforce 1 unique active proxy per process by default
      </label>
    </div>
    <div class="form-actions">
      <button class="btn-primary btn-sm" on:click={save} disabled={saving}>
        {saving ? 'Applying...' : 'Apply Live Config'}
      </button>
    </div>
  </div>
</div>

<style>
  .runtime-panel {
    padding: 16px;
    max-width: 620px;
  }
  .panel-header {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    gap: 12px;
    margin-bottom: 12px;
  }
  .panel-header h3 {
    font-size: 16px;
    margin: 0 0 4px;
  }
  .hint {
    margin: 0;
    font-size: 12px;
    color: var(--text-muted);
  }
  .config-form {
    background: var(--bg-secondary);
    padding: 14px;
    border-radius: var(--radius);
    border: 1px solid var(--border);
  }
  .form-row {
    display: flex;
    gap: 12px;
  }
  .form-group {
    flex: 1;
    margin-bottom: 12px;
  }
  .form-group label {
    display: block;
    font-size: 12px;
    font-weight: 600;
    color: var(--text-muted);
    margin-bottom: 4px;
  }
  .form-group input {
    width: 100%;
  }
  .toggles {
    display: flex;
    flex-direction: column;
    gap: 8px;
    margin-bottom: 12px;
  }
  .checkbox {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 13px;
  }
  .form-actions {
    display: flex;
    justify-content: flex-end;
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
