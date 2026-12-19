<script lang="ts">
  import { resource, watch } from 'runed';
  import FolderPlus from '@lucide/svelte/icons/folder-plus';
  import HardDrive from '@lucide/svelte/icons/hard-drive';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Lock from '@lucide/svelte/icons/lock';
  import Plus from '@lucide/svelte/icons/plus';
  import RefreshCw from '@lucide/svelte/icons/refresh-cw';
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
  import Save from '@lucide/svelte/icons/save';
  import Trash2 from '@lucide/svelte/icons/trash-2';
  import Unlock from '@lucide/svelte/icons/unlock';
  import X from '@lucide/svelte/icons/x';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import { unwrap } from '$lib/api/client';
  import { getConfig, listShares, patchConfig, rescanShares } from '$lib/api/generated/sdk.gen';
  import type { ConfigView, ShareDir, SharesSummary } from '$lib/api/generated/types.gen';
  import { useSseEvent } from '$lib/stores/sseHooks';
  import { daemonStatus } from '$lib/stores/status.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import {
    formatBytes,
    formatDurationMs,
    formatFullDateTime,
    formatRelativeTime,
  } from '$lib/utils/format';

  const EMPTY_SUMMARY: SharesSummary = {
    roots: [],
    file_count: 0,
    total_size: 0,
    scanning: false,
  };

  interface ShareDraft {
    shares: ShareDir[];
    share_filters: string[];
    search_enabled: boolean;
    reveal_buddy_shares: boolean;
    rescan_on_startup: boolean;
  }

  let triggerBusy = $state(false);
  let saving = $state(false);
  let draft = $state<ShareDraft | null>(null);
  let newVirtualName = $state('');
  let newPath = $state('');
  let newBuddyOnly = $state(false);
  let newFilter = $state('');

  const sharesRes = resource(
    () => null,
    async (_v, _prev, { signal }) => unwrap(listShares({ signal })),
    { once: true },
  );

  function draftFromConfig(cfg: ConfigView): ShareDraft {
    return {
      shares: (cfg.shares ?? []).map((s) => ({
        virtual_name: s.virtual_name,
        path: s.path,
        buddy_only: Boolean(s.buddy_only),
      })),
      share_filters: [...(cfg.share_filters ?? [])],
      search_enabled: Boolean(cfg.search_enabled),
      reveal_buddy_shares: Boolean(cfg.reveal_buddy_shares),
      rescan_on_startup: Boolean(cfg.rescan_on_startup),
    };
  }

  const configRes = resource(
    () => null,
    async (_v, _prev, { signal }) => {
      const cfg = await unwrap(getConfig({ signal }));
      draft = draftFromConfig(cfg);
      return cfg;
    },
    { once: true },
  );

  let summary = $derived(sharesRes.current ?? EMPTY_SUMMARY);
  let loading = $derived(sharesRes.loading && !sharesRes.current && !draft);

  let isDirty = $derived.by(() => {
    const cfg = configRes.current;
    if (!cfg || !draft) return false;
    return JSON.stringify(draftFromConfig(cfg)) !== JSON.stringify(draft);
  });

  let activeRoots = $derived(draft ? draft.shares : (summary.roots ?? []));
  let publicCount = $derived(activeRoots.filter((r) => !r.buddy_only).length);
  let buddyCount = $derived(activeRoots.filter((r) => r.buddy_only).length);

  watch(
    () => [sharesRes.error, configRes.error] as const,
    ([sErr, cErr]) => {
      const err = sErr || cErr;
      if (err) {
        toasts.error(err instanceof Error ? err.message : 'Failed to load shares');
      }
    },
  );

  useSseEvent('shares.updated', (ev) => {
    sharesRes.mutate(ev);
  });

  async function triggerRescan(force: boolean): Promise<void> {
    triggerBusy = true;
    try {
      await unwrap(rescanShares({ body: { force } }));
      toasts.success(force ? 'Forced share rescan started' : 'Share rescan started');
      await sharesRes.refetch();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to trigger rescan');
    } finally {
      triggerBusy = false;
    }
  }

  function addShareFolder(event: SubmitEvent): void {
    event.preventDefault();
    if (!draft) return;
    const path = newPath.trim();
    if (!path) return;
    const fallbackName = path.split(/[\\/]/).filter(Boolean).pop() || 'music';
    const virtual_name = newVirtualName.trim() || fallbackName;
    draft.shares = [...draft.shares, { virtual_name, path, buddy_only: newBuddyOnly }];
    newVirtualName = '';
    newPath = '';
    newBuddyOnly = false;
  }

  function removeShare(index: number): void {
    if (!draft) return;
    draft.shares = draft.shares.filter((_, i) => i !== index);
  }

  function toggleShareTier(index: number): void {
    if (!draft) return;
    draft.shares = draft.shares.map((s, i) =>
      i === index ? { ...s, buddy_only: !s.buddy_only } : s,
    );
  }

  function addFilterPattern(event: SubmitEvent): void {
    event.preventDefault();
    if (!draft) return;
    const pat = newFilter.trim();
    if (!pat) return;
    if (!draft.share_filters.includes(pat)) {
      draft.share_filters = [...draft.share_filters, pat];
    }
    newFilter = '';
  }

  function removeFilterPattern(pat: string): void {
    if (!draft) return;
    draft.share_filters = draft.share_filters.filter((f) => f !== pat);
  }

  function resetChanges(): void {
    if (configRes.current) {
      draft = draftFromConfig(configRes.current);
    }
  }

  async function saveChanges(): Promise<void> {
    if (!draft || saving) return;
    saving = true;
    try {
      const updated = await unwrap(
        patchConfig({
          body: {
            search_enabled: draft.search_enabled,
            reveal_buddy_shares: draft.reveal_buddy_shares,
            rescan_on_startup: draft.rescan_on_startup,
            share_filters: draft.share_filters,
            shares: draft.shares.map((s) => ({
              virtual_name: s.virtual_name.trim(),
              path: s.path.trim(),
              buddy_only: Boolean(s.buddy_only),
            })),
          },
        }),
      );
      configRes.mutate(updated);
      draft = draftFromConfig(updated);
      await Promise.all([sharesRes.refetch(), daemonStatus.refresh()]);
      toasts.success('Share settings saved & rescan queued');
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to save share settings');
    } finally {
      saving = false;
    }
  }
</script>

<PageFrame label="Shared folders">
  {#snippet toolbar()}
    <strong>Local Shares</strong>
    {#if summary.scanning}
      <span class="badge badge-accent">
        <span class="spin" aria-hidden="true"><LoaderCircle size={11} /></span>
        Scanning...
      </span>
    {/if}
    {#if isDirty}
      <span class="badge badge-warn">Unsaved changes</span>
    {/if}

    <div class="spacer"></div>

    {#if isDirty}
      <button type="button" class="btn btn-ghost" disabled={saving} onclick={resetChanges}>
        <RotateCcw size={13} />
        Discard
      </button>
      <button
        type="button"
        class="btn btn-primary"
        disabled={saving}
        onclick={() => void saveChanges()}
      >
        {#if saving}
          <span class="spin" aria-hidden="true"><LoaderCircle size={13} /></span>
          Saving...
        {:else}
          <Save size={13} />
          Save Shares
        {/if}
      </button>
    {/if}

    <button
      type="button"
      class="btn"
      disabled={triggerBusy || summary.scanning}
      onclick={() => triggerRescan(false)}
    >
      <span class:spin={triggerBusy || summary.scanning}>
        <RefreshCw size={13} />
      </span>
      Rescan
    </button>
    <button
      type="button"
      class="btn"
      class:btn-primary={!isDirty}
      disabled={triggerBusy || summary.scanning}
      onclick={() => triggerRescan(true)}
    >
      Force Rescan
    </button>
  {/snippet}

  {#if summary.scanning}
    <div class="loading-bar" aria-hidden="true"></div>
  {/if}

  {#if loading}
    <LoadingState title="Loading shared directories..." />
  {:else if (sharesRes.error || configRes.error) && !draft && !sharesRes.current}
    <EmptyState
      title="Failed to load shares"
      hint={(sharesRes.error || configRes.error) instanceof Error
        ? (sharesRes.error || configRes.error)?.message
        : 'Unable to reach daemon'}
      alert
    >
      <button
        type="button"
        class="btn btn-primary"
        onclick={() => {
          void sharesRes.refetch();
          void configRes.refetch();
        }}
      >
        Retry
      </button>
    </EmptyState>
  {:else}
    <div class="shares-scroll">
      <div class="shares-shell">
        {#if summary.error}
          <div class="error-banner" role="alert">
            Last share scan failed: {summary.error}
          </div>
        {/if}
        <div class="stats-grid">
          <div class="panel stat-card">
            <span class="stat-label">Shared Files</span>
            <strong class="stat-val tabular-nums">{summary.file_count.toLocaleString()}</strong>
          </div>
          <div class="panel stat-card">
            <span class="stat-label">Total Size</span>
            <strong class="stat-val tabular-nums">{formatBytes(summary.total_size)}</strong>
          </div>
          <div class="panel stat-card">
            <span class="stat-label">Share Roots</span>
            <strong class="stat-val tabular-nums">
              {activeRoots.length}
              <span class="stat-sub">
                ({publicCount} public{buddyCount > 0 ? ` · ${buddyCount} buddy` : ''})
              </span>
            </strong>
          </div>
          <div class="panel stat-card">
            <span class="stat-label">Last Scan</span>
            <strong class="stat-val tabular-nums">
              <time
                datetime={summary.last_scan_at ?? ''}
                title={formatFullDateTime(summary.last_scan_at)}
              >
                {formatRelativeTime(summary.last_scan_at)}
              </time>
              {#if summary.last_scan_duration_ms}
                <span class="stat-sub">({formatDurationMs(summary.last_scan_duration_ms)})</span>
              {/if}
            </strong>
          </div>
        </div>

        <div class="shares-layout">
          <section class="panel sec-card" aria-label="Shared directories">
            <header class="sec-head">
              <div>
                <h2 class="sec-title">Shared Directories</h2>
                <p class="sec-sub">Map local folders to virtual names peers browse on Soulseek.</p>
              </div>
            </header>

            {#if draft}
              <form class="add-share-form" onsubmit={addShareFolder}>
                <input
                  class="field share-virt-in"
                  type="text"
                  bind:value={newVirtualName}
                  placeholder="Virtual name (e.g. music)"
                  aria-label="New virtual share name"
                />
                <input
                  class="field grow"
                  type="text"
                  bind:value={newPath}
                  placeholder="/path/to/music"
                  aria-label="New share disk path"
                />
                <label class="chk">
                  <input type="checkbox" bind:checked={newBuddyOnly} />
                  Buddy only
                </label>
                <button type="submit" class="btn btn-primary" disabled={!newPath.trim()}>
                  <FolderPlus size={14} />
                  Add
                </button>
              </form>
            {/if}

            {#if activeRoots.length === 0}
              <EmptyState
                title="No shared folders configured"
                hint="Add a local directory above to begin indexing and sharing files."
              >
                {#snippet icon()}<HardDrive size={26} />{/snippet}
              </EmptyState>
            {:else}
              <ul class="roots-list">
                {#each activeRoots as root, idx (`${idx}:${root.virtual_name}:${root.path}`)}
                  <li class="root-row">
                    <div class="root-main">
                      {#if draft}
                        <div class="root-edit-row">
                          <input
                            class="field field-sm root-virt-edit mono"
                            type="text"
                            bind:value={draft.shares[idx]!.virtual_name}
                            aria-label="Virtual name for share {idx + 1}"
                          />
                          <input
                            class="field field-sm grow mono"
                            type="text"
                            bind:value={draft.shares[idx]!.path}
                            aria-label="Disk path for share {idx + 1}"
                          />
                        </div>
                      {:else}
                        <strong class="mono">{root.virtual_name}</strong>
                        <span class="mono muted">{root.path}</span>
                      {/if}
                    </div>
                    <div class="root-actions">
                      <button
                        type="button"
                        class="btn btn-sm"
                        class:btn-accent-soft={root.buddy_only}
                        disabled={!draft}
                        aria-pressed={root.buddy_only}
                        title={root.buddy_only
                          ? 'Shared with buddies only (click to make public)'
                          : 'Shared publicly (click to restrict to buddies)'}
                        onclick={() => toggleShareTier(idx)}
                      >
                        {#if root.buddy_only}
                          <Lock size={12} />
                          Buddy only
                        {:else}
                          <Unlock size={12} />
                          Public
                        {/if}
                      </button>
                      {#if draft}
                        <button
                          type="button"
                          class="btn btn-sm btn-danger btn-icon"
                          aria-label="Remove share {root.virtual_name || idx + 1}"
                          onclick={() => removeShare(idx)}
                        >
                          <Trash2 size={12} />
                        </button>
                      {/if}
                    </div>
                  </li>
                {/each}
              </ul>
            {/if}
          </section>

          <section class="panel sec-card" aria-label="Sharing visibility and ignore filters">
            <header class="sec-head">
              <div>
                <h2 class="sec-title">Visibility & Ignore Filters</h2>
                <p class="sec-sub">
                  Control search responses, buddy lock visibility, and exclusions.
                </p>
              </div>
            </header>

            {#if draft}
              <div class="policy-list">
                <label class="policy-row">
                  <input type="checkbox" bind:checked={draft.search_enabled} />
                  <span>
                    <strong>Respond to inbound searches</strong>
                    <span class="muted block">Allow peers to find your shared files via search</span
                    >
                  </span>
                </label>

                <label class="policy-row">
                  <input type="checkbox" bind:checked={draft.reveal_buddy_shares} />
                  <span>
                    <strong>Reveal buddy-only shares as locked</strong>
                    <span class="muted block">Non-buddies see locked folders when browsing</span>
                  </span>
                </label>

                <label class="policy-row">
                  <input type="checkbox" bind:checked={draft.rescan_on_startup} />
                  <span>
                    <strong>Rescan shares on startup</strong>
                    <span class="muted block">Automatically refresh catalog when daemon boots</span>
                  </span>
                </label>
              </div>

              <div class="filters-box">
                <span class="filters-label">Ignore Patterns</span>
                <form class="add-filter-form" onsubmit={addFilterPattern}>
                  <input
                    class="field field-sm grow mono"
                    type="text"
                    bind:value={newFilter}
                    placeholder="e.g. *.tmp, .DS_Store, Thumbs.db"
                    aria-label="Add share ignore pattern"
                  />
                  <button type="submit" class="btn btn-sm" disabled={!newFilter.trim()}>
                    <Plus size={12} />
                    Add
                  </button>
                </form>

                {#if draft.share_filters.length === 0}
                  <p class="muted">No ignore patterns configured.</p>
                {:else}
                  <ul class="chip-list">
                    {#each draft.share_filters as pat (pat)}
                      <li class="filter-tag mono">
                        <span>{pat}</span>
                        <button
                          type="button"
                          class="tag-rm"
                          aria-label="Remove filter {pat}"
                          onclick={() => removeFilterPattern(pat)}
                        >
                          <X size={11} />
                        </button>
                      </li>
                    {/each}
                  </ul>
                {/if}
              </div>
            {:else}
              <p class="muted">Loading share policies...</p>
            {/if}
          </section>
        </div>
      </div>
    </div>
  {/if}
</PageFrame>

<style>
  .shares-scroll {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
  }

  .shares-shell {
    display: flex;
    flex-direction: column;
    gap: 0.875rem;
    padding: 0.875rem;
  }

  .stats-grid {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 0.65rem;
  }

  .stat-card {
    padding: 0.68rem 0.85rem;
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    min-width: 0;
  }

  .stat-label {
    font-size: 11.5px;
    color: var(--color-text-muted);
  }

  .stat-val {
    font-size: 15px;
    line-height: 1.3;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .stat-sub {
    font-size: 11.5px;
    font-weight: 400;
    color: var(--color-text-muted);
  }

  .shares-layout {
    display: grid;
    grid-template-columns: minmax(0, 1.45fr) minmax(19rem, 1fr);
    gap: 0.875rem;
    align-items: start;
  }

  .sec-card {
    padding: 0.9rem;
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
    min-width: 0;
  }

  .sec-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.5rem;
  }

  .sec-title {
    margin: 0;
    font-size: 13.5px;
    font-weight: 600;
  }

  .sec-sub {
    margin: 0.15rem 0 0;
    font-size: 12px;
    color: var(--color-text-muted);
  }

  .add-share-form {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
    padding: 0.6rem;
    border-radius: var(--radius-sm);
    background-color: var(--color-bg);
    border: 1px solid var(--color-border);
  }

  .share-virt-in {
    width: 10.5rem;
  }

  .chk {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    font-size: 12.5px;
    white-space: nowrap;
  }

  .roots-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    border: 1px solid var(--color-border);
    border-radius: var(--radius-sm);
    overflow: hidden;
  }

  .root-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.5rem;
    padding: 0.5rem 0.6rem;
    background-color: var(--color-bg);
    border-bottom: 1px solid var(--color-border);
  }

  .root-row:last-child {
    border-bottom: none;
  }

  .root-main {
    flex: 1 1 16rem;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
  }

  .root-edit-row {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    flex-wrap: wrap;
  }

  .root-virt-edit {
    width: 8.5rem;
  }

  .root-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    flex-shrink: 0;
  }

  .policy-list {
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
  }

  .policy-row {
    display: flex;
    align-items: flex-start;
    gap: 0.55rem;
    padding: 0.5rem 0.6rem;
    border-radius: var(--radius-sm);
    background-color: var(--color-bg);
    border: 1px solid var(--color-border);
    cursor: pointer;
    font-size: 12.5px;
  }

  .policy-row input {
    margin-top: 0.15rem;
  }

  .block {
    display: block;
    font-size: 11.5px;
  }

  .filters-box {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    padding-top: 0.35rem;
    border-top: 1px solid var(--color-border);
  }

  .filters-label {
    font-size: 12px;
    font-weight: 600;
    color: var(--color-text-muted);
  }

  .add-filter-form {
    display: flex;
    gap: 0.4rem;
  }

  .chip-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-wrap: wrap;
    gap: 0.35rem;
  }

  .filter-tag {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    padding: 0.18rem 0.45rem;
    border-radius: var(--radius-pill);
    background-color: var(--color-surface-elevated);
    border: 1px solid var(--color-border-strong);
    font-size: 11.5px;
  }

  .tag-rm {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border: none;
    background: transparent;
    padding: 0.1rem;
    color: var(--color-text-muted);
    border-radius: var(--radius-pill);
  }

  .tag-rm:hover {
    color: var(--color-danger);
  }

  @media (max-width: 960px) {
    .shares-layout {
      grid-template-columns: 1fr;
    }
  }

  @media (max-width: 760px) {
    .shares-shell {
      padding: 0.75rem;
      gap: 0.75rem;
    }

    .stats-grid {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 0.5rem;
    }

    .share-virt-in,
    .root-virt-edit {
      flex: 1 1 8rem;
      width: auto;
    }
  }
</style>
