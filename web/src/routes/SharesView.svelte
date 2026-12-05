<script lang="ts">
  import { resource, watch } from 'runed';
  import { LoaderCircle, RefreshCw, Settings } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import { unwrap } from '$lib/api/client';
  import { listShares, rescanShares } from '$lib/api/generated/sdk.gen';
  import type { ShareDir, SharesSummary } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import { formatBytes, formatTimestamp } from '$lib/utils/format';

  const EMPTY_SUMMARY: SharesSummary = {
    roots: [],
    file_count: 0,
    total_size: 0,
    scanning: false,
  };

  let triggerBusy = $state(false);

  const sharesRes = resource(
    () => null,
    async (_v, _prev, { signal }) => unwrap(listShares({ signal })),
    { once: true },
  );

  let summary = $derived(sharesRes.current ?? EMPTY_SUMMARY);
  let loading = $derived(sharesRes.loading && !sharesRes.current);

  watch(
    () => sharesRes.error,
    (err) => {
      if (err) {
        toasts.error(err instanceof Error ? err.message : 'Failed to load shares');
      }
    },
  );

  $effect(() => {
    return sse.on('shares.updated', (ev) => {
      sharesRes.mutate(ev);
    });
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
</script>

<section class="shares-page" aria-label="Shared folders">
  <div class="toolbar">
    <strong>Local Shares</strong>
    {#if summary.scanning}
      <span class="badge badge-accent">
        <span class="spin" aria-hidden="true"><LoaderCircle size={11} /></span>
        Scanning...
      </span>
    {/if}
    <div class="spacer"></div>
    <button
      type="button"
      class="btn btn-sm"
      onclick={() => router.navigate('settings')}
      title="Edit shared folders in Settings"
    >
      <Settings size={13} />
      Manage Folders
    </button>
    <button
      type="button"
      class="btn btn-sm"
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
      class="btn btn-sm btn-primary"
      disabled={triggerBusy || summary.scanning}
      onclick={() => triggerRescan(true)}
    >
      Force Rescan
    </button>
  </div>

  {#if summary.scanning}
    <div class="loading-bar" aria-hidden="true"></div>
  {/if}

  {#if loading}
    <LoadingState title="Loading shared directories..." />
  {:else}
    <div class="stats-row">
      <div class="panel stat-card">
        <span class="stat-label">Shared Files</span>
        <strong class="stat-val tabular-nums">{summary.file_count.toLocaleString()}</strong>
      </div>
      <div class="panel stat-card">
        <span class="stat-label">Total Size</span>
        <strong class="stat-val tabular-nums">{formatBytes(summary.total_size)}</strong>
      </div>
      <div class="panel stat-card">
        <span class="stat-label">Last Scan</span>
        <strong class="stat-val tabular-nums">{formatTimestamp(summary.last_scan_at)}</strong>
      </div>
    </div>

    {#snippet virtCell(r: ShareDir)}
      <code>{r.virtual_name}</code>
    {/snippet}

    {#snippet pathCell(r: ShareDir)}
      <span class="mono">{r.path}</span>
    {/snippet}

    {#snippet tierCell(r: ShareDir)}
      <span class="badge {r.buddy_only ? 'badge-accent' : ''}">
        {r.buddy_only ? 'buddy only' : 'public'}
      </span>
    {/snippet}

    <DataTable
      rows={summary.roots ?? []}
      rowKey={(r) => `${r.virtual_name}:${r.path}`}
      columns={[
        { key: 'virt', label: 'Virtual Name', width: '22%', cell: virtCell },
        { key: 'path', label: 'Disk Path', width: '63%', cell: pathCell },
        { key: 'tier', label: 'Access Tier', width: '15%', cell: tierCell },
      ] satisfies Array<TableColumn<ShareDir>>}
      emptyText="No share directories configured yet. Click Manage Folders to add shared directories."
    />
  {/if}
</section>

<style>
  .shares-page {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
  }

  .spacer {
    flex: 1;
  }

  .stats-row {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 0.75rem;
    padding: 0.875rem;
  }

  .stat-card {
    padding: 0.75rem 0.875rem;
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
  }

  .stat-label {
    font-size: 11.5px;
    color: var(--color-text-muted);
  }

  .stat-val {
    font-size: 16px;
  }

  .mono {
    font-family: var(--font-mono);
    font-size: 12px;
  }
</style>
