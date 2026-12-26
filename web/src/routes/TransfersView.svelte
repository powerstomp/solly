<script lang="ts">
  import { Debounced, watch } from 'runed';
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
  import FilenameText from '$lib/components/FilenameText.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import ModalDialog from '$lib/components/ModalDialog.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import Pager from '$lib/components/Pager.svelte';
  import StatusBadge from '$lib/components/StatusBadge.svelte';
  import TransferGroupList from '$lib/components/transfers/TransferGroupList.svelte';
  import TransferProgress from '$lib/components/transfers/TransferProgress.svelte';
  import type { TransferDto } from '$lib/api/generated/types.gen';
  import { uiPrefs } from '$lib/stores/preferences.svelte';
  import { isAllCompletedGroup, type TransferFolderGroup } from '$lib/stores/transferGrouping';
  import {
    transfersStore,
    type TransferSortCol,
    type TransferStateFilter,
  } from '$lib/stores/transfers.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';
  import { viewState } from '$lib/stores/viewState.svelte';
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

  const tv = viewState.transfers;
  let confirmClearErrorsOpen = $state(false);

  const debouncedUser = new Debounced(() => tv.userInput.trim(), 220);
  let userQuery = $derived(tv.userInput.trim() ? debouncedUser.current : '');

  const collapsedUsers = tv.collapsedUsers;
  const folderOverrides = tv.folderOverrides;

  let grouped = $derived(uiPrefs.transfersLayout === 'grouped');
  let pageLimit = $derived(grouped ? 30 : 100);
  let scrollKey = $derived(
    `transfers:${grouped ? 'grouped' : 'flat'}:${tv.direction}:${tv.stateFilter}:${tv.offset}`,
  );

  function resetCurrentScroll(): void {
    viewState.clearScroll(scrollKey);
  }

  let sourceList = $derived(
    tv.direction === 'download' ? transfersStore.downloads : transfersStore.uploads,
  );
  let rows = $derived(sourceList);
  let serverCounts = $derived(
    tv.direction === 'download' ? transfersStore.downloadCounts : transfersStore.uploadCounts,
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
    tv.direction === 'download' ? transfersStore.downloadTotal : transfersStore.uploadTotal,
  );
  let totalUsers = $derived(
    tv.direction === 'download'
      ? transfersStore.downloadTotalUsers
      : transfersStore.uploadTotalUsers,
  );
  let activeTotal = $derived(grouped ? totalUsers : totalItems);

  watch(
    () => [grouped, userQuery, tv.sortBy, tv.sortDir] as const,
    () => {
      tv.offset = 0;
      resetCurrentScroll();
    },
    { lazy: true },
  );

  watch(
    () =>
      [
        tv.direction,
        tv.stateFilter,
        userQuery,
        grouped,
        tv.sortBy,
        tv.sortDir,
        pageLimit,
        tv.offset,
      ] as const,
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

  function itemProgressTone(t: TransferDto): 'ok' | 'danger' | 'warn' | 'accent' {
    if (t.state === 'completed') return 'ok';
    if (t.state === 'errored') return 'danger';
    if (t.state === 'paused') return 'warn';
    return 'accent';
  }

  function formatTransferSpeedCell(t: TransferDto): string {
    if (t.state === 'transferring' && t.speed_bps > 0) {
      return formatSpeed(t.speed_bps);
    }
    if (t.state === 'queued' && t.queue_pos > 0) {
      return `#${t.queue_pos}`;
    }
    return '—';
  }

  function switchDirection(next: 'download' | 'upload'): void {
    if (tv.direction === next) return;
    tv.direction = next;
    tv.offset = 0;
  }

  function handleDirectionKeyDown(event: KeyboardEvent): void {
    if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
      event.preventDefault();
      switchDirection(tv.direction === 'download' ? 'upload' : 'download');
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
    return tv.stateFilter === 'all' && isAllCompletedGroup(fg.counts);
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
      ? `Showing users ${totalUsers === 0 ? 0 : tv.offset + 1}–${Math.min(
          tv.offset + pageLimit,
          totalUsers,
        )} of ${totalUsers.toLocaleString()} (${totalItems.toLocaleString()} transfer${
          totalItems === 1 ? '' : 's'
        })`
      : `Showing ${totalItems === 0 ? 0 : tv.offset + 1}–${Math.min(
          tv.offset + pageLimit,
          totalItems,
        )} of ${totalItems.toLocaleString()} transfer${totalItems === 1 ? '' : 's'}`,
  );
</script>

{#snippet fileCell(t: TransferDto)}
  {@const name = basenameVirtPath(t.virt_path)}
  <div class="file-cell" title={t.virt_path}>
    <div class="file-line">
      <FileTypeIcon {name} />
      <span class="file-name"><FilenameText {name} /></span>
    </div>
    {#if t.error}
      <span class="file-err" title={t.error}>{t.error}</span>
    {/if}
  </div>
{/snippet}

{#snippet userCell(t: TransferDto)}
  <button type="button" class="user-link" onclick={() => void userInfoModal.open(t.username)}>
    {t.username}
  </button>
{/snippet}

{#snippet stateCell(t: TransferDto)}
  <StatusBadge
    kind="transfer"
    value={t.state}
    suffix={t.state === 'queued' && t.queue_pos > 0 ? `#${t.queue_pos}` : ''}
  />
{/snippet}

{#snippet progressCell(t: TransferDto)}
  {@const pct = formatPercent(t.bytes_done, t.size)}
  <TransferProgress
    {pct}
    tone={itemProgressTone(t)}
    label={t.state === 'completed'
      ? formatBytes(t.size)
      : `${pct.toFixed(0)}% (${formatBytes(t.bytes_done)} / ${formatBytes(t.size)})`}
  />
{/snippet}

{#snippet speedCell(t: TransferDto)}
  {@const label = formatTransferSpeedCell(t)}
  <span class="tabular-nums" class:muted={label === '—'}>{label}</span>
{/snippet}

{#snippet actionsCell(t: TransferDto)}
  {@const rowBusy = transfersStore.isBusy(t.id)}
  <span class="row-actions">
    {#if t.state === 'transferring' || t.state === 'queued'}
      <button
        type="button"
        class="btn btn-sm btn-ghost btn-icon"
        disabled={rowBusy}
        title="Pause"
        aria-label="Pause transfer"
        onclick={() => transfersStore.action(tv.direction, t.id, 'pause')}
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
        onclick={() => transfersStore.action(tv.direction, t.id, 'resume')}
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
        onclick={() => transfersStore.action(tv.direction, t.id, 'retry')}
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
      onclick={() => transfersStore.action(tv.direction, t.id, 'remove', true)}
    >
      {#if rowBusy}
        <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
      {:else}
        <Trash2 size={12} />
      {/if}
    </button>
  </span>
{/snippet}

{#snippet transferMobileCard(t: TransferDto)}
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
        class:active={tv.direction === 'download'}
        aria-selected={tv.direction === 'download'}
        onclick={() => switchDirection('download')}
      >
        Downloads
        <span class="seg-count tabular-nums">{transfersStore.downloadCounts.all}</span>
      </button>
      <button
        type="button"
        role="tab"
        class="seg-btn"
        class:active={tv.direction === 'upload'}
        aria-selected={tv.direction === 'upload'}
        onclick={() => switchDirection('upload')}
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
          class:active={tv.stateFilter === st}
          class:seg-danger={st === 'errored' && cnt > 0 && tv.stateFilter !== st}
          onclick={() => {
            tv.stateFilter = st;
            tv.offset = 0;
            resetCurrentScroll();
          }}
        >
          <span>{label}</span>
          {#if st !== 'all' && cnt > 0}
            <span class="seg-count tabular-nums">{cnt}</span>
          {/if}
        </button>
      {/each}
    </div>

    <ClearableInput
      class="user-filter-input"
      showIcon
      value={tv.userInput}
      placeholder="Filter user..."
      ariaLabel="Filter transfers by username"
      clearLabel="Clear user filter"
      onInput={(v) => (tv.userInput = v)}
      onClear={() => {
        tv.userInput = '';
        debouncedUser.setImmediately('');
        tv.offset = 0;
        resetCurrentScroll();
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter') {
          debouncedUser.setImmediately(tv.userInput.trim());
          tv.offset = 0;
          resetCurrentScroll();
        } else if (e.key === 'Escape' && tv.userInput) {
          tv.userInput = '';
          debouncedUser.setImmediately('');
          tv.offset = 0;
          resetCurrentScroll();
        }
      }}
    />

    <div class="sort-controls">
      <select
        class="field field-sm"
        value={tv.sortBy}
        aria-label="Sort transfers by"
        onchange={(e) => {
          const nextSort = e.currentTarget.value as TransferSortCol;
          tv.sortBy = nextSort;
          tv.sortDir = nextSort === 'user' ? 'asc' : 'desc';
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
        title={tv.sortDir === 'asc'
          ? 'Ascending order (click to reverse)'
          : 'Descending order (click to reverse)'}
        aria-label="Toggle sort direction"
        onclick={() => (tv.sortDir = tv.sortDir === 'asc' ? 'desc' : 'asc')}
      >
        {#if tv.sortDir === 'asc'}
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
      <span class="toolbar-sep" aria-hidden="true"></span>
    {/if}

    <div class="clear-actions">
      <button
        type="button"
        class="btn btn-sm btn-ghost"
        disabled={(stateCounts.errored ?? 0) === 0 ||
          transfersStore.clearingKeys.has(`${tv.direction}:retry-errored`)}
        onclick={() => transfersStore.retryErrored(tv.direction, userQuery)}
      >
        {#if transfersStore.clearingKeys.has(`${tv.direction}:retry-errored`)}
          <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
        {/if}
        Retry errors
      </button>
      <button
        type="button"
        class="btn btn-sm btn-ghost"
        disabled={(stateCounts.completed ?? 0) === 0 ||
          transfersStore.clearingKeys.has(`${tv.direction}:completed`)}
        onclick={() => transfersStore.clear(tv.direction, ['completed'], userQuery)}
      >
        {#if transfersStore.clearingKeys.has(`${tv.direction}:completed`)}
          <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
        {/if}
        Clear done
      </button>
      <button
        type="button"
        class="btn btn-sm btn-ghost"
        class:seg-danger={(stateCounts.errored ?? 0) > 0}
        disabled={(stateCounts.errored ?? 0) === 0 ||
          transfersStore.clearingKeys.has(`${tv.direction}:errored`)}
        onclick={() => (confirmClearErrorsOpen = true)}
      >
        {#if transfersStore.clearingKeys.has(`${tv.direction}:errored`)}
          <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
        {/if}
        Clear errors
      </button>
    </div>
  {/snippet}

  {#if transfersStore.loading && sourceList.length === 0}
    <LoadingState title="Loading {tv.direction}s..." />
  {:else if transfersStore.error && sourceList.length === 0}
    <EmptyState title="Failed to load {tv.direction}s" hint={transfersStore.error} alert>
      <button type="button" class="btn btn-primary" onclick={() => void transfersStore.refresh()}>
        Retry
      </button>
    </EmptyState>
  {:else if uiPrefs.transfersLayout === 'grouped'}
    <TransferGroupList
      direction={tv.direction}
      stateFilter={tv.stateFilter}
      {userGroups}
      isUserCollapsed={(u) => collapsedUsers.has(u)}
      {isFolderCollapsed}
      onToggleUser={toggleUser}
      onToggleFolder={toggleFolder}
      onShowAllStates={() => (tv.stateFilter = 'all')}
      {scrollKey}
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
      loadingText="Loading {tv.direction}s..."
      mobileCard={transferMobileCard}
      {scrollKey}
      columns={[
        { key: 'file', label: 'File', width: '34%', cell: fileCell },
        { key: 'user', label: 'Peer', width: '12%', cell: userCell },
        { key: 'state', label: 'State', width: '12%', cell: stateCell },
        { key: 'progress', label: 'Progress', width: '24%', cell: progressCell },
        { key: 'speed', label: 'Speed', align: 'right', width: '10%', cell: speedCell },
        { key: 'actions', label: '', align: 'right', width: '80px', cell: actionsCell },
      ] satisfies Array<TableColumn<TransferDto>>}
      emptyText="No {tv.direction}s matching filter"
    />
  {/if}

  {#if activeTotal > 0}
    <Pager
      summary={pagerSummary}
      offset={tv.offset}
      limit={pageLimit}
      total={activeTotal}
      onPrev={() => {
        tv.offset = Math.max(0, tv.offset - pageLimit);
        resetCurrentScroll();
      }}
      onNext={() => {
        tv.offset += pageLimit;
        resetCurrentScroll();
      }}
    />
  {/if}
</PageFrame>

<ModalDialog
  open={confirmClearErrorsOpen}
  labelledBy="clear-errors-title"
  maxWidth="min(92vw, 24rem)"
  onClose={() => (confirmClearErrorsOpen = false)}
>
  <h2 id="clear-errors-title" class="modal-title">Clear errored {tv.direction}s?</h2>
  <p class="modal-desc">
    Remove {stateCounts.errored ?? 0} errored {tv.direction}{(stateCounts.errored ?? 0) === 1
      ? ''
      : 's'}{userQuery ? ` matching "${userQuery}"` : ''}? You won't be able to retry them after
    clearing.
  </p>
  {#snippet footer()}
    <button type="button" class="btn btn-sm" onclick={() => (confirmClearErrorsOpen = false)}>
      Cancel
    </button>
    <button
      type="button"
      class="btn btn-sm btn-danger"
      onclick={() => {
        confirmClearErrorsOpen = false;
        void transfersStore.clear(tv.direction, ['errored'], userQuery);
      }}
    >
      Clear errors
    </button>
  {/snippet}
</ModalDialog>

<style>
  :global(.user-filter-input) {
    width: 12rem;
  }

  .sort-controls,
  .clear-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
  }

  .toolbar-sep {
    width: 1px;
    height: 1.35rem;
    background-color: var(--color-border-strong);
    margin: 0 0.15rem;
  }

  .modal-title {
    margin: 0;
    font-size: 15px;
    font-weight: 600;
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
    display: inline-flex;
    min-width: 0;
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
