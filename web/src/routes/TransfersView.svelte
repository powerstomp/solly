<script lang="ts">
  import { SvelteMap, SvelteSet } from 'svelte/reactivity';
  import {
    ArrowDownUp,
    ChevronDown,
    ChevronRight,
    Folder,
    FolderSearch,
    Pause,
    Play,
    RotateCcw,
    Search,
    Trash2,
    X,
  } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import type { Snapshot } from '$lib/api/generated/types.gen';
  import { uiPrefs } from '$lib/stores/preferences.svelte';
  import { router } from '$lib/stores/router.svelte';
  import {
    groupTransfersByUserAndFolder,
    isAllCompletedGroup,
    type TransferFolderGroup,
    type TransferStateCounts,
  } from '$lib/stores/transferGrouping';
  import { transfersStore } from '$lib/stores/transfers.svelte';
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

  function folderParts(dir: string): { name: string; parent: string } {
    if (!dir || dir === '(root)') return { name: '(root)', parent: '' };
    const parts = dir.split(/[\\/]/).filter(Boolean);
    if (parts.length === 0) return { name: dir, parent: '' };
    return { name: parts[parts.length - 1]!, parent: parts.slice(0, -1).join('/') };
  }

  function progressTone(
    counts: TransferStateCounts,
    pct: number,
  ): 'ok' | 'danger' | 'warn' | 'accent' {
    if (counts.errored > 0 && counts.transferring === 0) return 'danger';
    if (pct >= 100 && counts.transferring === 0 && counts.queued === 0 && counts.errored === 0) {
      return 'ok';
    }
    if (counts.paused > 0 && counts.transferring === 0 && counts.queued === 0) return 'warn';
    return 'accent';
  }

  function itemProgressTone(t: Snapshot): 'ok' | 'danger' | 'warn' | 'accent' {
    if (t.state === 'completed') return 'ok';
    if (t.state === 'errored') return 'danger';
    if (t.state === 'paused') return 'warn';
    return 'accent';
  }

  function stateBadgeClass(st: string): string {
    if (st === 'completed') return 'badge-ok';
    if (st === 'transferring') return 'badge-accent';
    if (st === 'queued' || st === 'paused') return 'badge-warn';
    if (st === 'errored') return 'badge-danger';
    return '';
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

  function idsForStates(items: ReadonlyArray<Snapshot>, allowed: ReadonlyArray<string>): string[] {
    return items.filter((t) => allowed.includes(t.state)).map((t) => t.id);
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

  function formatCountSummary(c: TransferStateCounts): string {
    const parts: string[] = [];
    if (c.transferring > 0) parts.push(`${c.transferring} active`);
    if (c.queued > 0) parts.push(`${c.queued} queued`);
    if (c.paused > 0) parts.push(`${c.paused} paused`);
    if (c.completed > 0) parts.push(`${c.completed} done`);
    if (c.errored > 0) parts.push(`${c.errored} error`);
    return parts.join(' · ');
  }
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
  {@const tone = itemProgressTone(t)}
  <div class="progress-wrap">
    <div class="progress-track">
      <div class="progress-fill tone-{tone}" style:width="{pct.toFixed(1)}%"></div>
    </div>
    <span class="tabular-nums progress-text">
      {#if t.state === 'completed'}
        {formatBytes(t.size)}
      {:else}
        {pct.toFixed(0)}% ({formatBytes(t.bytes_done)} / {formatBytes(t.size)})
      {/if}
    </span>
  </div>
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
    <div class="grouped-wrap">
      {#if userGroups.length === 0}
        <div class="state-center">
          <span class="state-icon"><ArrowDownUp size={28} /></span>
          <h3 class="state-title">
            No {direction}s {stateFilter === 'all' ? 'yet' : `in "${stateFilter}"`}
          </h3>
          <p class="state-hint">
            {#if stateFilter !== 'all'}
              Switch back to “all” to see transfers in other states.
            {:else if direction === 'download'}
              Find files or folders in Search and queue them to see live progress here.
            {:else}
              Uploads appear here when remote peers request files from your shared directories.
            {/if}
          </p>
          {#if stateFilter !== 'all'}
            <button type="button" class="btn btn-sm" onclick={() => (stateFilter = 'all')}>
              Show all
            </button>
          {:else if direction === 'download'}
            <button
              type="button"
              class="btn btn-sm btn-primary"
              onclick={() => router.navigate('search')}
            >
              <Search size={13} />
              Go to Search
            </button>
          {/if}
        </div>
      {:else}
        {#each userGroups as ug (ug.username)}
          {@const userCollapsed = collapsedUsers.has(ug.username)}
          {@const userPct = formatPercent(ug.bytesDone, ug.totalSize)}
          {@const userTone = progressTone(ug.counts, userPct)}
          {@const userItems = ug.folders.flatMap((f) => f.items)}
          {@const userPausable = idsForStates(userItems, ['transferring', 'queued'])}
          {@const userResumable = idsForStates(userItems, ['paused'])}
          {@const userRetryable = idsForStates(userItems, ['errored'])}
          <section class="group-card">
            <div
              class="transfer-grid user-header clickable"
              role="button"
              tabindex="0"
              aria-expanded={!userCollapsed}
              onclick={() => toggleUser(ug.username)}
              onkeydown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault();
                  toggleUser(ug.username);
                }
              }}
            >
              <div class="group-left">
                <span class="toggle-btn" aria-hidden="true">
                  {#if userCollapsed}
                    <ChevronRight size={14} />
                  {:else}
                    <ChevronDown size={14} />
                  {/if}
                </span>

                <button
                  type="button"
                  class="user-link user-title"
                  onclick={(e) => {
                    e.stopPropagation();
                    router.navigate('browse', { user: ug.username });
                  }}
                >
                  {ug.username}
                </button>

                <span class="meta tabular-nums">
                  {ug.folders.length} folder{ug.folders.length === 1 ? '' : 's'} · {ug.fileCount}
                  file{ug.fileCount === 1 ? '' : 's'}
                </span>

                <span class="badge">{formatCountSummary(ug.counts)}</span>
              </div>

              <div class="col-prog group-progress">
                <div class="progress-track">
                  <div
                    class="progress-fill tone-{userTone}"
                    style:width="{userPct.toFixed(1)}%"
                  ></div>
                </div>
                <span class="tabular-nums progress-text">
                  {userPct.toFixed(0)}% ({formatBytes(ug.bytesDone)} / {formatBytes(ug.totalSize)})
                </span>
              </div>

              <span class="col-speed tabular-nums speed-col" class:muted={ug.speedBps === 0}>
                {ug.speedBps > 0 ? formatSpeed(ug.speedBps) : '—'}
              </span>

              <span class="col-act row-actions">
                {#if userPausable.length > 0}
                  <button
                    type="button"
                    class="btn btn-sm btn-ghost btn-icon"
                    title="Pause all for peer"
                    aria-label="Pause all for {ug.username}"
                    onclick={(e) => {
                      e.stopPropagation();
                      void transfersStore.batchAction(direction, userPausable, 'pause');
                    }}
                  >
                    <Pause size={12} />
                  </button>
                {/if}
                {#if userResumable.length > 0}
                  <button
                    type="button"
                    class="btn btn-sm btn-ghost btn-icon"
                    title="Resume all for peer"
                    aria-label="Resume all for {ug.username}"
                    onclick={(e) => {
                      e.stopPropagation();
                      void transfersStore.batchAction(direction, userResumable, 'resume');
                    }}
                  >
                    <Play size={12} />
                  </button>
                {/if}
                {#if userRetryable.length > 0}
                  <button
                    type="button"
                    class="btn btn-sm btn-ghost btn-icon"
                    title="Retry errored for peer"
                    aria-label="Retry errored for {ug.username}"
                    onclick={(e) => {
                      e.stopPropagation();
                      void transfersStore.batchAction(direction, userRetryable, 'retry');
                    }}
                  >
                    <RotateCcw size={12} />
                  </button>
                {/if}
                <button
                  type="button"
                  class="btn btn-sm btn-danger btn-icon"
                  title="Remove all for peer"
                  aria-label="Remove all for {ug.username}"
                  onclick={(e) => {
                    e.stopPropagation();
                    void transfersStore.batchAction(
                      direction,
                      userItems.map((i) => i.id),
                      'remove',
                      true,
                    );
                  }}
                >
                  <Trash2 size={12} />
                </button>
              </span>
            </div>

            {#if !userCollapsed}
              <div class="folders-list">
                {#each ug.folders as fg (fg.key)}
                  {@const folderCollapsed = isFolderCollapsed(fg)}
                  {@const folderPct = formatPercent(fg.bytesDone, fg.totalSize)}
                  {@const folderTone = progressTone(fg.counts, folderPct)}
                  {@const parts = folderParts(fg.folder)}
                  {@const folderPausable = idsForStates(fg.items, ['transferring', 'queued'])}
                  {@const folderResumable = idsForStates(fg.items, ['paused'])}
                  {@const folderRetryable = idsForStates(fg.items, ['errored'])}
                  <div class="folder-block">
                    <div
                      class="transfer-grid folder-header clickable"
                      role="button"
                      tabindex="0"
                      aria-expanded={!folderCollapsed}
                      onclick={() => toggleFolder(fg)}
                      onkeydown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault();
                          toggleFolder(fg);
                        }
                      }}
                    >
                      <div class="group-left">
                        <span class="toggle-btn" aria-hidden="true">
                          {#if folderCollapsed}
                            <ChevronRight size={13} />
                          {:else}
                            <ChevronDown size={13} />
                          {/if}
                        </span>

                        <span class="folder-icon" aria-hidden="true">
                          <Folder size={13} />
                        </span>
                        <span class="folder-label" title={fg.folder}>
                          <strong class="folder-name">{parts.name}</strong>
                          {#if parts.parent}
                            <span class="folder-parent">{parts.parent}</span>
                          {/if}
                        </span>

                        <span class="folder-meta tabular-nums">
                          <span class="meta">
                            {fg.items.length} file{fg.items.length === 1 ? '' : 's'}
                          </span>
                          <span class="badge">{formatCountSummary(fg.counts)}</span>
                        </span>
                      </div>

                      <div class="col-prog group-progress">
                        <div class="progress-track">
                          <div
                            class="progress-fill tone-{folderTone}"
                            style:width="{folderPct.toFixed(1)}%"
                          ></div>
                        </div>
                        <span class="tabular-nums progress-text">
                          {folderPct.toFixed(0)}% ({formatBytes(fg.bytesDone)} /{' '}
                          {formatBytes(fg.totalSize)})
                        </span>
                      </div>

                      <span
                        class="col-speed tabular-nums speed-col"
                        class:muted={fg.speedBps === 0}
                      >
                        {fg.speedBps > 0 ? formatSpeed(fg.speedBps) : '—'}
                      </span>

                      <span class="col-act row-actions">
                        <button
                          type="button"
                          class="btn btn-sm btn-ghost btn-icon"
                          title="Browse folder"
                          aria-label="Browse folder"
                          onclick={(e) => {
                            e.stopPropagation();
                            router.navigate('browse', {
                              user: fg.username,
                              ...(fg.folder !== '(root)' ? { path: fg.folder } : {}),
                            });
                          }}
                        >
                          <FolderSearch size={12} />
                        </button>
                        {#if folderPausable.length > 0}
                          <button
                            type="button"
                            class="btn btn-sm btn-ghost btn-icon"
                            title="Pause folder"
                            aria-label="Pause folder"
                            onclick={(e) => {
                              e.stopPropagation();
                              void transfersStore.batchAction(direction, folderPausable, 'pause');
                            }}
                          >
                            <Pause size={12} />
                          </button>
                        {/if}
                        {#if folderResumable.length > 0}
                          <button
                            type="button"
                            class="btn btn-sm btn-ghost btn-icon"
                            title="Resume folder"
                            aria-label="Resume folder"
                            onclick={(e) => {
                              e.stopPropagation();
                              void transfersStore.batchAction(direction, folderResumable, 'resume');
                            }}
                          >
                            <Play size={12} />
                          </button>
                        {/if}
                        {#if folderRetryable.length > 0}
                          <button
                            type="button"
                            class="btn btn-sm btn-ghost btn-icon"
                            title="Retry errored in folder"
                            aria-label="Retry errored in folder"
                            onclick={(e) => {
                              e.stopPropagation();
                              void transfersStore.batchAction(direction, folderRetryable, 'retry');
                            }}
                          >
                            <RotateCcw size={12} />
                          </button>
                        {/if}
                        <button
                          type="button"
                          class="btn btn-sm btn-danger btn-icon"
                          title="Remove folder"
                          aria-label="Remove folder"
                          onclick={(e) => {
                            e.stopPropagation();
                            void transfersStore.batchAction(
                              direction,
                              fg.items.map((i) => i.id),
                              'remove',
                              true,
                            );
                          }}
                        >
                          <Trash2 size={12} />
                        </button>
                      </span>
                    </div>

                    {#if !folderCollapsed}
                      <div class="file-rows">
                        {#each fg.items as item (item.id)}
                          <div class="transfer-grid file-row">
                            <div class="col-file">{@render fileCell(item)}</div>
                            <div class="col-state">{@render stateCell(item)}</div>
                            <div class="col-prog">{@render progressCell(item)}</div>
                            <div class="col-speed">{@render speedCell(item)}</div>
                            <div class="col-act">{@render actionsCell(item)}</div>
                          </div>
                        {/each}
                      </div>
                    {/if}
                  </div>
                {/each}
              </div>
            {/if}
          </section>
        {/each}
      {/if}
    </div>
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

  .grouped-wrap {
    flex: 1;
    min-height: 0;
    overflow: auto;
    padding: 0.625rem 0.875rem;
    display: flex;
    flex-direction: column;
    gap: 0.625rem;
  }

  .group-card {
    flex-shrink: 0;
    background-color: var(--color-surface);
    border: 1px solid var(--color-border);
    border-radius: 8px;
    overflow: hidden;
  }

  /* Shared 5-column track across user, folder, and file rows so progress bars align vertically */
  .transfer-grid {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 7rem 12.5rem 5.5rem 7.25rem;
    align-items: center;
    gap: 0.5rem;
    padding: 0.45rem 0.625rem;
  }

  .group-left {
    grid-column: 1 / 3;
    display: flex;
    align-items: center;
    gap: 0.45rem;
    min-width: 0;
  }

  .col-file {
    grid-column: 1;
    min-width: 0;
    padding-left: 2.35rem;
  }

  .col-state {
    grid-column: 2;
  }

  .col-prog {
    grid-column: 3;
  }

  .col-speed {
    grid-column: 4;
    text-align: right;
  }

  .col-act {
    grid-column: 5;
    display: flex;
    justify-content: flex-end;
  }

  .user-header {
    background-color: var(--color-surface-elevated);
    border-bottom: 1px solid var(--color-border);
  }

  .clickable {
    cursor: pointer;
    user-select: none;
    transition: background-color 110ms ease;
  }

  .user-header.clickable:hover,
  .folder-header.clickable:hover {
    background-color: var(--color-surface-hover);
  }

  .folders-list,
  .file-rows {
    display: flex;
    flex-direction: column;
  }

  .folder-block + .folder-block {
    border-top: 1px solid var(--color-border);
  }

  .folder-header {
    padding-left: 1.4rem;
    background-color: var(--color-surface);
    border-bottom: 1px solid var(--color-border);
  }

  .file-row {
    padding-top: 0.35rem;
    padding-bottom: 0.35rem;
    border-bottom: 1px solid var(--color-border);
    font-size: 12.5px;
  }

  .file-row:last-child {
    border-bottom: none;
  }

  .file-row:hover {
    background-color: var(--color-surface-hover);
  }

  .toggle-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 0.15rem;
    color: var(--color-text-muted);
    flex-shrink: 0;
  }

  .folder-icon {
    display: inline-flex;
    color: var(--color-text-muted);
    flex-shrink: 0;
  }

  .user-title {
    font-weight: 600;
    flex-shrink: 0;
  }

  .folder-label {
    flex: 1 1 12rem;
    display: inline-flex;
    align-items: baseline;
    gap: 0.45rem;
    min-width: 0;
    overflow: hidden;
  }

  .folder-name {
    flex: 0 1 auto;
    min-width: 0;
    font-size: 12.5px;
    font-weight: 600;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .folder-parent {
    flex: 0 8 auto;
    min-width: 0;
    max-width: 14rem;
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--color-text-dim);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .folder-meta {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    flex-shrink: 0;
  }

  .meta {
    font-size: 11.5px;
    color: var(--color-text-muted);
    white-space: nowrap;
  }

  .muted {
    color: var(--color-text-dim);
  }

  .speed-col {
    font-size: 12px;
    color: var(--color-text-muted);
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

  .progress-fill.tone-ok {
    background-color: var(--color-ok);
  }

  .progress-fill.tone-warn {
    background-color: var(--color-warn);
  }

  .progress-fill.tone-danger {
    background-color: var(--color-danger);
  }

  .progress-text {
    font-size: 11px;
    color: var(--color-text-muted);
  }

  @media (max-width: 820px) {
    .transfer-grid {
      grid-template-columns: minmax(0, 1fr) auto auto;
      gap: 0.35rem 0.5rem;
    }

    .group-left {
      grid-column: 1 / -1;
      flex-wrap: wrap;
    }

    .col-file {
      grid-column: 1 / -1;
      padding-left: 1.5rem;
    }

    .col-state {
      grid-column: 1;
      padding-left: 1.5rem;
    }

    .folder-header .col-prog,
    .user-header .col-prog {
      grid-column: 1 / 3;
    }

    .col-prog {
      grid-column: 2;
      min-width: 7.5rem;
    }

    .col-speed {
      display: none;
    }

    .col-act {
      grid-column: 3;
    }
  }
</style>
