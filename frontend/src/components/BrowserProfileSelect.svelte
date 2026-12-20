<script lang="ts">
  import { onMount } from 'svelte';
  import { ListBrowserProfiles } from '../../wailsjs/go/main/App';
  import type { BrowserProfile } from '../lib/types';

  export let browserProfileId = '';
  export let skipHistorySeed = false;
  export let disabled = false;

  let profiles: BrowserProfile[] = [];

  onMount(async () => {
    try {
      profiles = (await ListBrowserProfiles()) || [];
    } catch {
      profiles = [];
    }
  });
</script>

<div class="profile-seed-row">
  <label class="profile-seed-field">
    <span class="profile-seed-label">Browser History Profile</span>
    <select bind:value={browserProfileId} disabled={disabled || skipHistorySeed}>
      <option value="">Default active profile</option>
      {#each profiles as p}
        <option value={p.id}>
          {p.name}{p.isDefault ? ' [default]' : ''} ({p.entryCount} URLs)
        </option>
      {/each}
    </select>
  </label>
  <label class="checkbox-clean">
    <input type="checkbox" bind:checked={skipHistorySeed} {disabled} />
    Clean browser (skip history seed)
  </label>
</div>

<style>
  .profile-seed-row {
    display: flex;
    align-items: flex-end;
    gap: 12px;
    flex-wrap: wrap;
    margin-bottom: 10px;
  }
  .profile-seed-field {
    display: flex;
    flex-direction: column;
    gap: 4px;
    flex: 1;
    min-width: 200px;
  }
  .profile-seed-label {
    font-size: 11px;
    font-weight: 600;
    color: var(--text-muted);
    text-transform: uppercase;
  }
  .checkbox-clean {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 12px;
    color: var(--text-secondary);
    cursor: pointer;
    padding-bottom: 6px;
  }
</style>
