import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/svelte';
import { tick } from 'svelte';
import { proxies } from '../lib/store';

const mockApi = vi.hoisted(() => ({
  GetBrowserProfileSeedConfig: vi.fn(),
  GetManualBrowserStatus: vi.fn(),
  ListBrowserProfiles: vi.fn(),
  ListProxies: vi.fn(),
  GetBrowserHistory: vi.fn(),
  UpdateBrowserProfileSeedConfig: vi.fn(),
  CreateBrowserProfile: vi.fn(),
  DeleteBrowserProfile: vi.fn(),
  SetDefaultBrowserProfile: vi.fn(),
  LaunchManualBrowser: vi.fn(),
  StopManualBrowser: vi.fn(),
  DeleteBrowserHistoryEntry: vi.fn(),
  ClearBrowserHistory: vi.fn(),
  ExportBrowserHistoryDialog: vi.fn(),
  ImportBrowserHistoryDialog: vi.fn(),
}));

vi.mock('../../wailsjs/go/main/App', () => mockApi);

import ManualBrowserSettings from './ManualBrowserSettings.svelte';

describe('ManualBrowserSettings', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    proxies.set([]);
    mockApi.GetBrowserProfileSeedConfig.mockResolvedValue({
      seedIsolatedHistory: true,
      seedFullProfile: false,
      defaultBrowserProfile: 'default',
    });
    mockApi.GetManualBrowserStatus.mockResolvedValue({ running: false });
    mockApi.ListProxies.mockResolvedValue([]);
    mockApi.ListBrowserProfiles.mockResolvedValue([
      {
        id: 'default',
        name: 'Default',
        isDefault: true,
        entryCount: 1,
        cookieCount: 2,
        sizeBytes: 4096,
        hasHistory: true,
        hasCookies: true,
        hasStorage: true,
        hasFullSnapshot: false,
        manualOpen: false,
        createdAt: '2026-12-01T00:00:00Z',
        updatedAt: '2026-12-01T00:00:00Z',
      },
    ]);
    mockApi.GetBrowserHistory.mockResolvedValue({
      profileId: 'default',
      profileName: 'Default',
      total: 1,
      entries: [
        {
          url: 'https://example.org/warmup',
          title: 'Warmup Example',
          visitCount: 3,
          lastVisitAt: '2026-12-01T10:00:00Z',
          source: 'manual',
        },
      ],
    });
  });

  it('loads default seeding options, profiles, and history preview', async () => {
    render(ManualBrowserSettings);
    await waitFor(() => {
      expect(screen.getByText('Warmup Example')).not.toBeNull();
      expect(screen.getByText('https://example.org/warmup')).not.toBeNull();
    });
    expect(mockApi.GetBrowserProfileSeedConfig).toHaveBeenCalledTimes(1);
    expect(mockApi.ListBrowserProfiles).toHaveBeenCalledTimes(1);
    expect(mockApi.GetBrowserHistory).toHaveBeenCalledWith('default', '', 200);
  });

  it('creates a new profile and saves updated seed config', async () => {
    mockApi.CreateBrowserProfile.mockResolvedValue({
      id: 'warmup-us',
      name: 'Warmup US',
      isDefault: false,
      entryCount: 0,
      cookieCount: 0,
      sizeBytes: 0,
      hasHistory: false,
      hasCookies: false,
      hasStorage: false,
      hasFullSnapshot: false,
      manualOpen: false,
      createdAt: '2026-12-02T00:00:00Z',
      updatedAt: '2026-12-02T00:00:00Z',
    });
    mockApi.UpdateBrowserProfileSeedConfig.mockImplementation(async (cfg: any) => cfg);
    mockApi.LaunchManualBrowser.mockResolvedValue({
      running: true,
      profileId: 'default',
      profileName: 'Default',
      pid: 4242,
    });

    render(ManualBrowserSettings);
    await waitFor(() => expect(screen.getByText('Warmup Example')).not.toBeNull());

    const input = screen.getByLabelText('New profile name');
    await fireEvent.input(input, { target: { value: 'Warmup US' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Create Profile' }));
    await waitFor(() => {
      expect(mockApi.CreateBrowserProfile).toHaveBeenCalledWith('Warmup US');
    });

    await fireEvent.click(screen.getByRole('button', { name: 'Save Seeding Defaults' }));
    await tick();
    await waitFor(() => {
      expect(mockApi.UpdateBrowserProfileSeedConfig).toHaveBeenCalled();
    });

    await fireEvent.click(screen.getByRole('button', { name: 'Launch Manual Chrome' }));
    await waitFor(() => {
      expect(mockApi.LaunchManualBrowser).toHaveBeenCalled();
    });
  });
});
