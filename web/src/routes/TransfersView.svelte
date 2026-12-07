<script lang="ts">
  import { SvelteMap, SvelteSet } from 'svelte/reactivity';
  import { Pause, Play, RotateCcw, Trash2, X } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import StatusBadge from '$lib/components/StatusBadge.svelte';
  import TransferGroupList from '$lib/components/transfers/TransferGroupList.svelte';
  import TransferProgress from '$lib/components/transfers/TransferProgress.svelte';
  import type { Snapshot } from '$lib/api/generated/types.gen';
  import { uiPrefs } from '$lib/stores/preferences.svelte';
  import {
    groupTransfersByUserAndFolder,
    isAllCompletedGroup,
    type TransferFolderGroup,
  } from '$lib/stores/transferGrouping';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';
  import { basenameVirtPath, formatBytes, formatPercent, formatSpeed } from '$lib/utils/format';

  let direction = $state<'download' | 'upload'>('download');
  let stateFilter = $state<string>('all');
  let userInput = $state<string>('');
  let userQuery = $state<string>('');
  let offset = $state<number>(0);
  const collapsedUsers = new SvelteSet<string>();
  const folderOverrides = new SvelteMap<string, boolean>();

  const STATES = [
    ['all', 'All'],
    ['transferring', 'Transferring'],
    ['queued', 'Queued'],
    ['paused', 'Paused'],
    ['completed', 'Completed'],
    ['errored', 'Errored'],
  ] as const;

  let grouped = $derived(uiPrefs.transfersLayout === 'grouped');
  let pageLimit = $derived(grouped ? 30 : 100);

  let sourceList = $derived(
    direction === 'download' ? transfersStore.downloads : transfersStore.uploads,
  );

  let rows = $derived(
    stateFilter === 'all' ? sourceList : sourceList.filter((t) => t.state === stateFilter),
  );

  let serverCounts = $derived(
    direction === 'download' ? transfersStore.downloadCounts : transfersStore.uploadCounts,
  );

  let stateCounts = $derived<Record<string, number>>({
    all: serverCounts.all,
    transferring: serverCounts.transferring,
    queued: serverCounts.queued,
    paused: serverCounts.paused,
    completed: serverCounts.completed,
    errored: serverCounts.errored,
  });

  let totalItems = $derived(
    direction === 'download' ? transfersStore.downloadTotal : transfersStore.uploadTotal,
  );
  let totalUsers = $derived(
    direction === 'download' ? transfersStore.downloadTotalUsers : transfersStore.uploadTotalUsers,
  );
  let activeTotal = $derived(grouped ? totalUsers : totalItems);

  let userFilterTimer: ReturnType<typeof setTimeout> | null = null;
  function handleUserInput(value: string): void {
    userInput = value;
    if (userFilterTimer) clearTimeout(userFilterTimer);
    userFilterTimer = setTimeout(() => {
      userFilterTimer = null;
      if (userQuery !== value) {
        userQuery = value;
        offset = 0;
      }
    }, 220);
  }

  function clearUserFilter(): void {
    if (userFilterTimer) {
      clearTimeout(userFilterTimer);
      userFilterTimer = null;
    }
    userInput = '';
    if (userQuery !== '') {
      userQuery = '';
      offset = 0;
    }
  }

  function applyUserFilterNow(): void {
    if (userFilterTimer) {
      clearTimeout(userFilterTimer);
      userFilterTimer = null;
    }
    if (userQuery !== userInput) {
      userQuery = userInput;
      offset = 0;
    }
  }

  let prevGrouped: boolean | undefined;
  $effect(() => {
    if (prevGrouped !== undefined && prevGrouped !== grouped) {
      offset = 0;
    }
    prevGrouped = grouped;
  });

  $effect(() => {
    void transfersStore
      .loadPage({
        direction,
        state: stateFilter,
        q: userQuery,
        grouped,
        limit: pageLimit,
        offset,
      })
      .catch(() => {});
  });

  let userGroups = $derived(groupTransfersByUserAndFolder(rows));

  function itemProgressTone(t: Snapshot): 'ok' | 'danger' | 'warn' | 'accent' {
    if (t.state === 'completed') return 'ok';
    if (t.state === 'errored') return 'danger';
    if (t.state === 'paused') return 'warn';
    return 'accent';
  }

  function formatTransferSpeedCell(t: Snapshot): string {
    if (t.state === 'transferring' && t.speed_bps > 0) {
      return formatSpeed(t.speed_bps);
    }
    if (t.state === 'queued' && t.queue_pos > 0) {
      return `#${t.queue_pos}`;
    }
    return '—';
  }

  function toggleUser(username: string): void {
    if (collapsedUsers.has(username)) {
      collapsedUsers.delete(username);
    } else {
      collapsedUsers.add(username);
    }
  }

  function isFolderCollapsed(fg: TransferFolderGroup): boolean {
    const manual = folderOverrides.get(fg.key);
    if (manual !== undefined) return manual;
    return stateFilter === 'all' && isAllCompletedGroup(fg.counts);
  }

  function toggleFolder(fg: TransferFolderGroup): void {
    folderOverrides.set(fg.key, !isFolderCollapsed(fg));
  }

  function expandAll(): void {
    collapsedUsers.clear();
    folderOverrides.clear();
    for (const ug of userGroups) {
      for (const fg of ug.folders) {
        folderOverrides.set(fg.key, false);
      }
    }
  }

  function collapseAll(): void {
    collapsedUsers.clear();
    folderOverrides.clear();
    for (const ug of userGroups) {
      collapsedUsers.add(ug.username);
    }
  }

  let allCollapsed = $derived(
    userGroups.length > 0 &&
      userGroups.every(
        (ug) => collapsedUsers.has(ug.username) || ug.folders.every((fg) => isFolderCollapsed(fg)),
      ),
  );
</script>

{#snippet fileCell(t: Snapshot)}
  {@const name = basenameVirtPath(t.virt_path)}
  <div class="file-cell" title={t.virt_path}>
    <div class="file-line">
      <FileTypeIcon {name} />
      <span class="file-name">{name}</span>
    </div>
    {#if t.error}
      <span class="file-err" title={t.error}>{t.error}</span>
    {/if}
  </div>
{/snippet}

{#snippet userCell(t: Snapshot)}
  <button type="button" class="user-link" onclick={() => void userInfoModal.open(t.username)}>
    {t.username}
  </button>
{/snippet}

{#snippet stateCell(t: Snapshot)}
  <StatusBadge
    kind="transfer"
    value={t.state}
    suffix={t.state === 'queued' && t.queue_pos > 0 ? `#${t.queue_pos}` : ''}
  />
{/snippet}

{#snippet progressCell(t: Snapshot)}
  {@const pct = formatPercent(t.bytes_done, t.size)}
  <TransferProgress
    {pct}
    tone={itemProgressTone(t)}
    label={t.state === 'completed'
      ? formatBytes(t.size)
      : `${pct.toFixed(0)}% (${formatBytes(t.bytes_done)} / ${formatBytes(t.size)})`}
  />
{/snippet}

{#snippet speedCell(t: Snapshot)}
  {@const label = formatTransferSpeedCell(t)}
  <span class="tabular-nums" class:muted={label === '—'}>{label}</span>
{/snippet}

{#snippet actionsCell(t: Snapshot)}
  <span class="row-actions">
    {#if t.state === 'transferring' || t.state === 'queued'}
      <button
        type="button"
        class="btn btn-sm btn-ghost btn-icon"
        title="Pause"
        aria-label="Pause transfer"
        onclick={() => transfersStore.action(direction, t.id, 'pause')}
      >
        <Pause size={12} />
      </button>
    {:else if t.state === 'paused'}
      <button
        type="button"
        class="btn btn-sm btn-ghost btn-icon"
        title="Resume"
        aria-label="Resume transfer"
        onclick={() => transfersStore.action(direction, t.id, 'resume')}
      >
        <Play size={12} />
      </button>
    {:else if t.state === 'errored'}
      <button
        type="button"
        class="btn btn-sm btn-ghost btn-icon"
        title="Retry"
        aria-label="Retry transfer"
        onclick={() => transfersStore.action(direction, t.id, 'retry')}
      >
        <RotateCcw size={12} />
      </button>
    {/if}
    <button
      type="button"
      class="btn btn-sm btn-danger btn-icon"
      title="Remove"
      aria-label="Remove transfer"
      onclick={() => transfersStore.action(direction, t.id, 'remove', true)}
    >
      <Trash2 size={12} />
    </button>
  </span>
{/snippet}

<PageFrame label="Transfers">
  {#snippet toolbar()}
    <div class="seg-group" role="tablist" aria-label="Transfer direction">
      <button
        type="button"
        role="tab"
        class="seg-btn"
        class:active={direction === 'download'}
        aria-selected={direction === 'download'}
        onclick={() => {
          direction = 'download';
          offset = 0;
          collapsedUsers.clear();
          folderOverrides.clear();
        }}
      >
        Downloads
        <span class="seg-count tabular-nums">{transfersStore.downloadCounts.all}</span>
      </button>
      <button
        type="button"
        role="tab"
        class="seg-btn"
        class:active={direction === 'upload'}
        aria-selected={direction === 'upload'}
        onclick={() => {
          direction = 'upload';
          offset = 0;
          collapsedUsers.clear();
          folderOverrides.clear();
        }}
      >
        Uploads
        <span class="seg-count tabular-nums">{transfersStore.uploadCounts.all}</span>
      </button>
    </div>

    <div class="seg-group" role="group" aria-label="Filter by state">
      {#each STATES as [st, label] (st)}
        {@const cnt = stateCounts[st] ?? 0}
        <button
          type="button"
          class="seg-btn"
          class:active={stateFilter === st}
          onclick={() => {
            stateFilter = st;
            offset = 0;
          }}
        >
          <span>{label}</span>
          {#if cnt > 0}
            <span class="seg-count tabular-nums">{cnt}</span>
          {/if}
        </button>
      {/each}
    </div>

    <div class="user-filter-wrap">
      <input
        type="search"
        class="field user-filter-input"
        placeholder="Filter user..."
        aria-label="Filter transfers by username"
        value={userInput}
        oninput={(e) => handleUserInput(e.currentTarget.value)}
        onkeydown={(e) => {
          if (e.key === 'Enter') {
            applyUserFilterNow();
          } else if (e.key === 'Escape' && userInput) {
            clearUserFilter();
          }
        }}
      />
      {#if userInput}
        <button
          type="button"
          class="btn btn-sm btn-ghost btn-icon user-filter-clear"
          title="Clear user filter"
          aria-label="Clear user filter"
          onclick={clearUserFilter}
        >
          <X size={12} />
        </button>
      {/if}
    </div>

    <div class="spacer"></div>

    {#if uiPrefs.transfersLayout === 'grouped' && userGroups.length > 0}
      <button
        type="button"
        class="btn btn-ghost"
        onclick={() => (allCollapsed ? expandAll() : collapseAll())}
      >
        {allCollapsed ? 'Expand all' : 'Collapse all'}
      </button>
    {/if}

    <button
      type="button"
      class="btn btn-ghost"
      disabled={(stateCounts.completed ?? 0) === 0}
      onclick={() => transfersStore.clear(direction, ['completed'], userQuery)}
    >
      Clear Completed
    </button>
    <button
      type="button"
      class="btn btn-ghost"
      disabled={(stateCounts.errored ?? 0) === 0}
      onclick={() => transfersStore.clear(direction, ['errored'], userQuery)}
    >
      Clear Errored
    </button>
  {/snippet}

  {#if transfersStore.loading && sourceList.length === 0}
    <LoadingState title="Loading {direction}s..." />
  {:else if uiPrefs.transfersLayout === 'grouped'}
    <TransferGroupList
      {direction}
      {stateFilter}
      {userGroups}
      isUserCollapsed={(u) => collapsedUsers.has(u)}
      {isFolderCollapsed}
      onToggleUser={toggleUser}
      onToggleFolder={toggleFolder}
      onShowAllStates={() => (stateFilter = 'all')}
      {fileCell}
      {stateCell}
      {progressCell}
      {speedCell}
      {actionsCell}
    />
  {:else}
    <DataTable
      {rows}
      rowKey={(t) => t.id}
      loading={transfersStore.loading}
      loadingText="Loading {direction}s..."
      columns={[
        { key: 'file', label: 'File', width: '34%', cell: fileCell },
        { key: 'user', label: 'Peer', width: '12%', cell: userCell },
        { key: 'state', label: 'State', width: '12%', cell: stateCell },
        { key: 'progress', label: 'Progress', width: '24%', cell: progressCell },
        { key: 'speed', label: 'Speed', align: 'right', width: '10%', cell: speedCell },
        { key: 'actions', label: '', align: 'right', width: '80px', cell: actionsCell },
      ] satisfies Array<TableColumn<Snapshot>>}
      emptyText="No {direction}s matching filter"
    />
  {/if}

  {#if activeTotal > 0}
    <footer class="pager">
      <span class="muted tabular-nums">
        {#if grouped}
          Showing users {totalUsers === 0 ? 0 : offset + 1}–{Math.min(
            offset + pageLimit,
            totalUsers,
          )} of {totalUsers.toLocaleString()} ({totalItems.toLocaleString()} transfer{totalItems ===
          1
            ? ''
            : 's'})
        {:else}
          Showing {totalItems === 0 ? 0 : offset + 1}–{Math.min(offset + pageLimit, totalItems)} of{' '}
          {totalItems.toLocaleString()} transfer{totalItems === 1 ? '' : 's'}
        {/if}
      </span>
      <div class="pager-btns">
        <button
          type="button"
          class="btn btn-sm"
          disabled={offset === 0}
          onclick={() => (offset = Math.max(0, offset - pageLimit))}
        >
          Previous
        </button>
        <button
          type="button"
          class="btn btn-sm"
          disabled={offset + pageLimit >= activeTotal}
          onclick={() => (offset += pageLimit)}
        >
          Next
        </button>
      </div>
    </footer>
  {/if}
</PageFrame>

<style>
  .user-filter-wrap {
    position: relative;
    display: inline-flex;
    align-items: center;
  }

  .user-filter-input {
    width: 11.5rem;
    padding-right: 1.75rem;
  }

  .user-filter-clear {
    position: absolute;
    right: 0.2rem;
    width: 1.5rem;
    height: 1.5rem;
    min-height: 0;
    padding: 0;
  }

  .pager {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.45rem 0.875rem;
    border-top: 1px solid var(--color-border);
    background-color: var(--color-surface);
  }

  .pager-btns {
    display: flex;
    gap: 0.4rem;
  }

  .row-actions {
    display: inline-flex;
    align-items: center;
    justify-content: flex-end;
    gap: 0.25rem;
  }

  .muted {
    color: var(--color-text-dim);
  }

  .file-cell {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .file-line {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    min-width: 0;
  }

  .file-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .file-err {
    color: var(--color-danger);
    font-size: 11px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
