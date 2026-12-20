import type {
  Proxy,
  ProxyEngineSettings,
  ProxyProviderCatalogStats,
  ProxyProviderInput,
  ProxyProviderPreset,
  ProxyProviderView,
  ProviderSyncResult,
  ProviderTestResult,
} from './types';

function appBridge(): Record<string, (...args: unknown[]) => Promise<unknown>> {
  const win = window as unknown as { go?: { main?: { App?: Record<string, (...args: unknown[]) => Promise<unknown>> } } };
  const api = win?.go?.main?.App;
  if (!api) {
    throw new Error('FlowPilot desktop backend bridge is unavailable');
  }
  return api;
}

function invoke<T>(method: string, ...args: unknown[]): Promise<T> {
  const api = appBridge();
  const fn = api[method];
  if (typeof fn !== 'function') {
    return Promise.reject(new Error(`Backend method ${method} is not available yet — rebuild with Wails`));
  }
  return fn(...args) as Promise<T>;
}

export function listProxyProviderPresets(
  query = '',
  category = '',
  tier = '',
  setupMode = '',
): Promise<ProxyProviderPreset[]> {
  return invoke<ProxyProviderPreset[]>('ListProxyProviderPresets', query, category, tier, setupMode);
}

export function getProxyProviderCatalogStats(): Promise<ProxyProviderCatalogStats> {
  return invoke<ProxyProviderCatalogStats>('GetProxyProviderCatalogStats');
}

export function listConfiguredProxyProviders(): Promise<ProxyProviderView[]> {
  return invoke<ProxyProviderView[]>('ListConfiguredProxyProviders');
}

export function saveProxyProvider(input: ProxyProviderInput): Promise<ProxyProviderView> {
  return invoke<ProxyProviderView>('SaveProxyProvider', input);
}

export function quickSetupProxyProvider(input: ProxyProviderInput): Promise<ProviderSyncResult> {
  return invoke<ProviderSyncResult>('QuickSetupProxyProvider', input);
}

export function testProxyProviderInput(input: ProxyProviderInput): Promise<ProviderTestResult> {
  return invoke<ProviderTestResult>('TestProxyProviderInput', input);
}

export function testConfiguredProxyProvider(id: string): Promise<ProviderTestResult> {
  return invoke<ProviderTestResult>('TestConfiguredProxyProvider', id);
}

export function syncProxyProvider(id: string, runHealthCheck = true): Promise<ProviderSyncResult> {
  return invoke<ProviderSyncResult>('SyncProxyProvider', id, runHealthCheck);
}

export function syncAllProxyProviders(runHealthCheck = false): Promise<ProviderSyncResult[]> {
  return invoke<ProviderSyncResult[]>('SyncAllProxyProviders', runHealthCheck);
}

export function toggleProxyProvider(id: string, enabled: boolean): Promise<void> {
  return invoke<void>('ToggleProxyProvider', id, enabled);
}

export function deleteProxyProvider(id: string, removeProxies: boolean): Promise<void> {
  return invoke<void>('DeleteProxyProvider', id, removeProxies);
}

export function getProxyEngineSettings(): Promise<ProxyEngineSettings> {
  return invoke<ProxyEngineSettings>('GetProxyEngineSettings');
}

export function updateProxyEngineSettings(settings: ProxyEngineSettings): Promise<ProxyEngineSettings> {
  return invoke<ProxyEngineSettings>('UpdateProxyEngineSettings', settings);
}

export function bulkImportProxyText(rawText: string, defaultProtocol: string, defaultGeo: string): Promise<Proxy[]> {
  return invoke<Proxy[]>('BulkImportProxyText', rawText, defaultProtocol, defaultGeo);
}

export function testSingleProxy(id: string): Promise<ProviderTestResult> {
  return invoke<ProviderTestResult>('TestSingleProxy', id);
}
