import { render, screen, fireEvent, waitFor } from '@testing-library/svelte';
import { describe, expect, it, vi, beforeEach } from 'vitest';
import ProxyProviderSettings from './ProxyProviderSettings.svelte';

const mockPresets = [
  {
    id: 'proxyscrape-free',
    name: 'ProxyScrape (Free Live API)',
    website: 'proxyscrape.com',
    category: 'free',
    tier: 'free',
    startingPrice: '$0 (no key)',
    protocols: ['http', 'socks5'],
    proxyTypes: ['free'],
    setupMode: 'api_sync',
    authType: 'none',
    apiEndpoint: 'https://api.proxyscrape.com/v4/free-proxy-list/get',
    supportsGeo: true,
    supportsSticky: false,
    supportsRotating: false,
    supportsFreeTier: true,
    supportsApi: true,
    verifiedEndpoint: true,
    featured: true,
    oneClickZeroKey: true,
    highlights: 'Live free proxy API',
  },
  {
    id: 'dataimpulse',
    name: 'DataImpulse',
    website: 'dataimpulse.com',
    category: 'budget',
    tier: 'ultra_cheap',
    startingPrice: '$1.00/GB',
    protocols: ['http', 'socks5'],
    proxyTypes: ['residential'],
    setupMode: 'gateway_template',
    authType: 'userpass',
    gatewayHost: 'gw.dataimpulse.com',
    gatewayPort: 823,
    gatewayProtocol: 'http',
    usernameTemplate: '{user}__cr.{country};sessid.{session}',
    supportsGeo: true,
    supportsSticky: true,
    supportsRotating: true,
    supportsFreeTier: false,
    supportsApi: true,
    verifiedEndpoint: true,
    featured: true,
    highlights: 'Ultra-cheap PAYG residential',
  },
];

describe('ProxyProviderSettings', () => {
  const quickSetup = vi.fn().mockResolvedValue({
    providerId: 'p1',
    providerName: 'ProxyScrape (Free Live API)',
    fetched: 25,
    added: 25,
    updated: 0,
    skipped: 0,
    durationMs: 120,
    syncedAt: new Date().toISOString(),
  });

  beforeEach(() => {
    quickSetup.mockClear();
    (window as any).go = {
      main: {
        App: {
          ListProxyProviderPresets: vi.fn().mockResolvedValue(mockPresets),
          GetProxyProviderCatalogStats: vi.fn().mockResolvedValue({
            total: 158,
            zeroKey: 15,
            apiSync: 20,
            gateway: 40,
            categories: { free: 15, budget: 20 },
          }),
          ListConfiguredProxyProviders: vi.fn().mockResolvedValue([]),
          GetProxyEngineSettings: vi.fn().mockResolvedValue({
            proxyMode: 'auto',
            strategy: 'weighted_best',
            healthCheckUrl: 'https://api.ipify.org?format=json',
            healthCheckInterval: 30,
            healthCheckConcurrency: 50,
            maxFailures: 2,
            cooldownSeconds: 60,
            autoRotateOnFail: true,
            autoSyncEnabled: true,
          }),
          QuickSetupProxyProvider: quickSetup,
          ListProxies: vi.fn().mockResolvedValue([]),
        },
      },
    };
  });

  it('renders catalog stats and performs 1-click zero-key setup', async () => {
    render(ProxyProviderSettings);

    expect(await screen.findByText('ProxyScrape (Free Live API)')).toBeTruthy();
    expect(screen.getByText('158 presets')).toBeTruthy();

    const btn = screen.getByRole('button', { name: '1-Click Add & Sync' });
    await fireEvent.click(btn);

    await waitFor(() => {
      expect(quickSetup).toHaveBeenCalledTimes(1);
    });
    expect(await screen.findByText(/fetched 25, added 25/)).toBeTruthy();
  });

  it('filters catalog by search and opens quick setup form', async () => {
    render(ProxyProviderSettings);
    await screen.findByText('DataImpulse');

    const search = screen.getByPlaceholderText(/Search 150\+ providers/);
    await fireEvent.input(search, { target: { value: 'dataimpulse' } });

    expect(screen.queryByText('ProxyScrape (Free Live API)')).toBeNull();
    expect(screen.getByText('DataImpulse')).toBeTruthy();

    await fireEvent.click(screen.getByRole('button', { name: 'Quick Setup' }));
    expect(await screen.findByText(/1-Click Setup: DataImpulse/)).toBeTruthy();
    expect(screen.getByDisplayValue('gw.dataimpulse.com')).toBeTruthy();
  });
});
