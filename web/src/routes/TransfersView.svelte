<script lang="ts">
  import { Pause, Play, RotateCcw, Trash2 } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import type { Snapshot } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { basenameVirtPath, formatBytes, formatPercent, formatSpeed } from '$lib/utils/format';

  let direction = $state<'download' | 'upload'>('download');
  let stateFilter = $state<string>('all');

  const STATES = ['all', 'transferring', 'queued', 'paused', 'completed', 'errored'] as const;

  let sourceList = $derived(
    direction === 'download' ? transfersStore.downloads : transfersStore.uploads,
  );

  let rows = $derived(
    stateFilter === 'all' ? sourceList : sourceList.filter((t) => t.state === stateFilter),
  );

  function stateBadgeClass(st: string): string {
    if (st === 'completed') return 'badge-ok';
    if (st === 'transferring') return 'badge-accent';
    if (st === 'queued' || st === 'paused') return 'badge-warn';
    if (st === 'errored') return 'badge-danger';
    return '';
  }
</script>

<section class="transfers-page" aria-label="Transfers">
  <div class="toolbar">
    <div class="segmented" role="tablist" aria-label="Transfer direction">
      <button
        type="button"
        role="tab"
        class="btn btn-sm"
        class:btn-primary={direction === 'download'}
        aria-selected={direction === 'download'}
        onclick={() => (direction = 'download')}
      >
        Downloads ({transfersStore.downloads.length})
      </button>
      <button
        type="button"
        role="tab"
        class="btn btn-sm"
        class:btn-primary={direction === 'upload'}
        aria-selected={direction === 'upload'}
        onclick={() => (direction = 'upload')}
      >
        Uploads ({transfersStore.uploads.length})
      </button>
    </div>

    <div class="state-pills">
      {#each STATES as st (st)}
        <button
          type="button"
          class="btn btn-sm"
          class:btn-primary={stateFilter === st}
          onclick={() => (stateFilter = st)}
        >
          {st}
        </button>
      {/each}
    </div>

    <div class="spacer"></div>

    <button
      type="button"
      class="btn btn-sm"
      onclick={() => transfersStore.clear(direction, ['completed'])}
    >
      Clear Completed
    </button>
    <button
      type="button"
      class="btn btn-sm"
      onclick={() => transfersStore.clear(direction, ['errored'])}
    >
      Clear Errored
    </button>
  </div>

  {#snippet fileCell(t: Snapshot)}
    <div class="file-cell" title={t.virt_path}>
      <span class="file-name">{basenameVirtPath(t.virt_path)}</span>
      {#if t.error}
        <span class="file-err">{t.error}</span>
      {/if}
    </div>
  {/snippet}

  {#snippet userCell(t: Snapshot)}
    <button
      type="button"
      class="user-link"
      onclick={() => router.navigate('browse', { user: t.username })}
    >
      {t.username}
    </button>
  {/snippet}

  {#snippet stateCell(t: Snapshot)}
    <span class="badge {stateBadgeClass(t.state)}">
      {t.state}
      {#if t.state === 'queued' && t.queue_pos > 0}
        #{t.queue_pos}
      {/if}
    </span>
  {/snippet}

  {#snippet progressCell(t: Snapshot)}
    {@const pct = formatPercent(t.bytes_done, t.size)}
    <div class="progress-wrap">
      <div class="progress-track">
        <div class="progress-fill" style:width="{pct.toFixed(1)}%"></div>
      </div>
      <span class="tabular-nums progress-text">
        {pct.toFixed(0)}% ({formatBytes(t.bytes_done)} / {formatBytes(t.size)})
      </span>
    </div>
  {/snippet}

  {#snippet speedCell(t: Snapshot)}
    <span class="tabular-nums">{formatSpeed(t.speed_bps)}</span>
  {/snippet}

  {#snippet actionsCell(t: Snapshot)}
    <span class="row-actions">
      {#if t.state === 'transferring' || t.state === 'queued'}
        <button
          type="button"
          class="btn btn-sm"
          title="Pause"
          onclick={() => transfersStore.action(direction, t.id, 'pause')}
        >
          <Pause size={12} />
        </button>
      {:else if t.state === 'paused'}
        <button
          type="button"
          class="btn btn-sm"
          title="Resume"
          onclick={() => transfersStore.action(direction, t.id, 'resume')}
        >
          <Play size={12} />
        </button>
      {:else if t.state === 'errored'}
        <button
          type="button"
          class="btn btn-sm"
          title="Retry"
          onclick={() => transfersStore.action(direction, t.id, 'retry')}
        >
          <RotateCcw size={12} />
        </button>
      {/if}
      <button
        type="button"
        class="btn btn-sm btn-danger"
        title="Remove"
        onclick={() => transfersStore.action(direction, t.id, 'remove', true)}
      >
        <Trash2 size={12} />
      </button>
    </span>
  {/snippet}

  <DataTable
    {rows}
    rowKey={(t) => t.id}
    columns={[
      { key: 'file', label: 'File', width: '32%', cell: fileCell },
      { key: 'user', label: 'Peer', width: '12%', cell: userCell },
      { key: 'state', label: 'State', width: '12%', cell: stateCell },
      { key: 'progress', label: 'Progress', width: '26%', cell: progressCell },
      { key: 'speed', label: 'Speed', align: 'right', width: '10%', cell: speedCell },
      { key: 'actions', label: '', align: 'right', width: '90px', cell: actionsCell },
    ] satisfies Array<TableColumn<Snapshot>>}
    emptyText="No {direction}s matching filter"
  />
</section>

<style>
  .transfers-page {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
  }

  .segmented,
  .state-pills,
  .row-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }

  .spacer {
    flex: 1;
  }

  .file-cell {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .file-name {
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .file-err {
    color: var(--color-danger);
    font-size: 11px;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .user-link {
    border: none;
    background: transparent;
    padding: 0;
    color: var(--color-accent);
  }

  .user-link:hover {
    text-decoration: underline;
  }

  .progress-wrap {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
  }

  .progress-track {
    height: 5px;
    width: 100%;
    border-radius: 999px;
    background-color: var(--color-bg);
    overflow: hidden;
  }

  .progress-fill {
    height: 100%;
    background-color: var(--color-accent);
    transition: width 250ms linear;
  }

  .progress-text {
    font-size: 11px;
    color: var(--color-text-muted);
  }
</style>
