<script lang="ts">
  import { Debounced, watch } from 'runed';
  import { SvelteMap, SvelteSet } from 'svelte/reactivity';
  import ArrowDown from '@lucide/svelte/icons/arrow-down';
  import ArrowUp from '@lucide/svelte/icons/arrow-up';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Pause from '@lucide/svelte/icons/pause';
  import Play from '@lucide/svelte/icons/play';
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
  import Trash2 from '@lucide/svelte/icons/trash-2';
  import ClearableInput from '$lib/components/ClearableInput.svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import Pager from '$lib/components/Pager.svelte';
  import StatusBadge from '$lib/components/StatusBadge.svelte';
  import TransferGroupList from '$lib/components/transfers/TransferGroupList.svelte';
  import TransferProgress from '$lib/components/transfers/TransferProgress.svelte';
  import type { Snapshot } from '$lib/api/generated/types.gen';
  import { uiPrefs } from '$lib/stores/preferences.svelte';
  import { isAllCompletedGroup, type TransferFolderGroup } from '$lib/stores/transferGrouping';
  import {
    transfersStore,
    type TransferSortCol,
    type TransferStateFilter,
  } from '$lib/stores/transfers.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';
  import { basenameVirtPath, formatBytes, formatPercent, formatSpeed } from '$lib/utils/format';
  import { groupTransfersByUserAndFolder } from '$lib/stores/transferGrouping';

  const STATES = [
    ['all', 'All'],
    ['transferring', 'Active'],
    ['queued', 'Queued'],
    ['paused', 'Paused'],
    ['completed', 'Done'],
    ['errored', 'Error'],
  ] as const;

  let direction = $state<'download' | 'upload'>('download');
  let stateFilter = $state<TransferStateFilter>('all');
  let sortBy = $state<TransferSortCol>('status');
  let sortDir = $state<'asc' | 'desc'>('desc');
  let userInput = $state<string>('');
  let offset = $state<number>(0);

  const debouncedUser = new Debounced(() => userInput.trim(), 220);
  let userQuery = $derived(userInput.trim() ? debouncedUser.current : '');

  const collapsedUsers = new SvelteSet<string>();
  const folderOverrides = new SvelteMap<string, boolean>();

  let grouped = $derived(uiPrefs.transfersLayout === 'grouped');
  let pageLimit = $derived(grouped ? 30 : 100);

  let sourceList = $derived(
    direction === 'download' ? transfersStore.downloads : transfersStore.uploads,
  );
  let rows = $derived(sourceList);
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

  watch(
    () => [grouped, userQuery, sortBy, sortDir] as const,
    () => {
      offset = 0;
    },
    { lazy: true },
  );

  watch(
    () => [direction, stateFilter, userQuery, grouped, sortBy, sortDir, pageLimit, offset] as const,
    ([dir, state, q, isGrouped, sort, sDir, limit, off]) => {
      void transfersStore
        .loadPage({
          direction: dir,
          state,
          q,
          grouped: isGrouped,
          sort,
          dir: sDir,
          limit,
          offset: off,
        })
        .catch(() => {});
    },
  );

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

  function switchDirection(next: 'download' | 'upload'): void {
    if (direction === next) return;
    direction = next;
    offset = 0;
    collapsedUsers.clear();
    folderOverrides.clear();
  }

  function handleDirectionKeyDown(event: KeyboardEvent): void {
    if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
      event.preventDefault();
      switchDirection(direction === 'download' ? 'upload' : 'download');
    }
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

  let pagerSummary = $derived(
    grouped
      ? `Showing users ${totalUsers === 0 ? 0 : offset + 1}–${Math.min(
          offset + pageLimit,
          totalUsers,
        )} of ${totalUsers.toLocaleString()} (${totalItems.toLocaleString()} transfer${
          totalItems === 1 ? '' : 's'
        })`
      : `Showing ${totalItems === 0 ? 0 : offset + 1}–${Math.min(
          offset + pageLimit,
          totalItems,
        )} of ${totalItems.toLocaleString()} transfer${totalItems === 1 ? '' : 's'}`,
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
  {@const rowBusy = transfersStore.isBusy(t.id)}
  <span class="row-actions">
    {#if t.state === 'transferring' || t.state === 'queued'}
      <button
        type="button"
        class="btn btn-sm btn-ghost btn-icon"
        disabled={rowBusy}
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
        disabled={rowBusy}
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
        disabled={rowBusy}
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
      disabled={rowBusy}
      title="Remove"
      aria-label="Remove transfer"
      onclick={() => transfersStore.action(direction, t.id, 'remove', true)}
    >
      {#if rowBusy}
        <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
      {:else}
        <Trash2 size={12} />
      {/if}
    </button>
  </span>
{/snippet}

{#snippet transferMobileCard(t: Snapshot)}
  <div class="mc-top">
    <div class="mc-file">{@render fileCell(t)}</div>
    {@render stateCell(t)}
  </div>
  <div class="mc-prog">{@render progressCell(t)}</div>
  <div class="mc-bottom">
    <div class="mc-peer">
      {@render userCell(t)}
      <span class="muted">·</span>
      {@render speedCell(t)}
    </div>
    {@render actionsCell(t)}
  </div>
{/snippet}

<PageFrame label="Transfers">
  {#snippet toolbar()}
    <div
      class="seg-group"
      role="tablist"
      aria-label="Transfer direction"
      tabindex={-1}
      onkeydown={handleDirectionKeyDown}
    >
      <button
        type="button"
        role="tab"
        class="seg-btn"
        class:active={direction === 'download'}
        aria-selected={direction === 'download'}
        onclick={() => switchDirection('download')}
      >
        Downloads
        <span class="seg-count tabular-nums">{transfersStore.downloadCounts.all}</span>
        {#if transfersStore.downloadCounts.transferring > 0}
          <span class="badge badge-accent tabular-nums" title="Active downloads">
            ↓{transfersStore.downloadCounts.transferring}
          </span>
        {/if}
        {#if transfersStore.downloadCounts.errored > 0}
          <span class="badge badge-danger tabular-nums" title="Errored downloads">
            !{transfersStore.downloadCounts.errored}
          </span>
        {/if}
      </button>
      <button
        type="button"
        role="tab"
        class="seg-btn"
        class:active={direction === 'upload'}
        aria-selected={direction === 'upload'}
        onclick={() => switchDirection('upload')}
      >
        Uploads
        <span class="seg-count tabular-nums">{transfersStore.uploadCounts.all}</span>
        {#if transfersStore.uploadCounts.transferring > 0}
          <span class="badge badge-accent tabular-nums" title="Active uploads">
            ↑{transfersStore.uploadCounts.transferring}
          </span>
        {/if}
        {#if transfersStore.uploadCounts.errored > 0}
          <span class="badge badge-danger tabular-nums" title="Errored uploads">
            !{transfersStore.uploadCounts.errored}
          </span>
        {/if}
      </button>
    </div>

    <div class="seg-group" role="group" aria-label="Filter by state">
      {#each STATES as [st, label] (st)}
        {@const cnt = stateCounts[st] ?? 0}
        <button
          type="button"
          class="seg-btn"
          class:active={stateFilter === st}
          class:seg-danger={st === 'errored' && cnt > 0}
          onclick={() => {
            stateFilter = st;
            offset = 0;
          }}
        >
          <span>{label}</span>
          {#if cnt > 0}
            <span class="seg-count tabular-nums" class:badge-danger={st === 'errored'}>
              {cnt}
            </span>
          {/if}
        </button>
      {/each}
    </div>

    <ClearableInput
      class="user-filter-input"
      showIcon
      value={userInput}
      placeholder="Filter user..."
      ariaLabel="Filter transfers by username"
      clearLabel="Clear user filter"
      onInput={(v) => (userInput = v)}
      onClear={() => {
        userInput = '';
        debouncedUser.setImmediately('');
        offset = 0;
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter') {
          debouncedUser.setImmediately(userInput.trim());
          offset = 0;
        } else if (e.key === 'Escape' && userInput) {
          userInput = '';
          debouncedUser.setImmediately('');
          offset = 0;
        }
      }}
    />

    <div class="sort-controls">
      <select
        class="field field-sm"
        value={sortBy}
        aria-label="Sort transfers by"
        onchange={(e) => {
          const nextSort = e.currentTarget.value as TransferSortCol;
          sortBy = nextSort;
          sortDir = nextSort === 'user' ? 'asc' : 'desc';
        }}
      >
        <option value="status">Sort: Status</option>
        <option value="created">Sort: Queue order</option>
        <option value="recent">Sort: Recent</option>
        <option value="user">Sort: User</option>
      </select>
      <button
        type="button"
        class="btn btn-sm btn-ghost btn-icon"
        title={sortDir === 'asc'
          ? 'Ascending order (click to reverse)'
          : 'Descending order (click to reverse)'}
        aria-label="Toggle sort direction"
        onclick={() => (sortDir = sortDir === 'asc' ? 'desc' : 'asc')}
      >
        {#if sortDir === 'asc'}
          <ArrowUp size={13} />
        {:else}
          <ArrowDown size={13} />
        {/if}
      </button>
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
      disabled={(stateCounts.completed ?? 0) === 0 ||
        transfersStore.clearingKeys.has(`${direction}:completed`)}
      onclick={() => transfersStore.clear(direction, ['completed'], userQuery)}
    >
      {#if transfersStore.clearingKeys.has(`${direction}:completed`)}
        <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
      {/if}
      Clear Completed
    </button>
    <button
      type="button"
      class="btn btn-ghost"
      disabled={(stateCounts.errored ?? 0) === 0 ||
        transfersStore.clearingKeys.has(`${direction}:errored`)}
      onclick={() => transfersStore.clear(direction, ['errored'], userQuery)}
    >
      {#if transfersStore.clearingKeys.has(`${direction}:errored`)}
        <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
      {/if}
      Clear Errored
    </button>
  {/snippet}

  {#if transfersStore.loading && sourceList.length === 0}
    <LoadingState title="Loading {direction}s..." />
  {:else if transfersStore.error && sourceList.length === 0}
    <EmptyState title="Failed to load {direction}s" hint={transfersStore.error} alert>
      <button type="button" class="btn btn-primary" onclick={() => void transfersStore.refresh()}>
        Retry
      </button>
    </EmptyState>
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
      mobileCard={transferMobileCard}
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
    <Pager
      summary={pagerSummary}
      {offset}
      limit={pageLimit}
      total={activeTotal}
      onPrev={() => (offset = Math.max(0, offset - pageLimit))}
      onNext={() => (offset += pageLimit)}
    />
  {/if}
</PageFrame>

<style>
  :global(.user-filter-input) {
    width: 12rem;
  }

  .sort-controls {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
  }

  .seg-danger {
    color: var(--color-danger);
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

  .mc-top,
  .mc-bottom {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }

  .mc-file {
    min-width: 0;
    flex: 1;
  }

  .mc-peer {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    font-size: 12px;
    min-width: 0;
  }

  @media (max-width: 760px) {
    :global(.user-filter-input) {
      flex: 1 1 10rem;
      width: auto;
    }
  }
</style>
