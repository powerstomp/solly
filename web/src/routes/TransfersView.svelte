<script lang="ts">
  import { SvelteSet } from 'svelte/reactivity';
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
  } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import type { Snapshot } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import {
    groupTransfersByUserAndFolder,
    type TransferStateCounts,
  } from '$lib/stores/transferGrouping';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { basenameVirtPath, formatBytes, formatPercent, formatSpeed } from '$lib/utils/format';

  let direction = $state<'download' | 'upload'>('download');
  let stateFilter = $state<string>('all');
  let viewMode = $state<'grouped' | 'flat'>('grouped');
  const collapsedUsers = new SvelteSet<string>();
  const collapsedFolders = new SvelteSet<string>();

  const STATES = ['all', 'transferring', 'queued', 'paused', 'completed', 'errored'] as const;

  let sourceList = $derived(
    direction === 'download' ? transfersStore.downloads : transfersStore.uploads,
  );

  let rows = $derived(
    stateFilter === 'all' ? sourceList : sourceList.filter((t) => t.state === stateFilter),
  );

  let stateCounts = $derived.by(() => {
    const counts: Record<string, number> = {
      all: sourceList.length,
      transferring: 0,
      queued: 0,
      paused: 0,
      completed: 0,
      errored: 0,
    };
    for (const item of sourceList) {
      counts[item.state] = (counts[item.state] ?? 0) + 1;
    }
    return counts;
  });

  let userGroups = $derived(groupTransfersByUserAndFolder(rows));

  function folderParts(dir: string): { name: string; parent: string } {
    if (!dir || dir === '(root)') return { name: '(root)', parent: '' };
    const parts = dir.split(/[\\/]/).filter(Boolean);
    if (parts.length === 0) return { name: dir, parent: '' };
    return { name: parts[parts.length - 1]!, parent: parts.slice(0, -1).join('/') };
  }

  function progressTone(counts: TransferStateCounts, pct: number): 'ok' | 'danger' | 'accent' {
    if (counts.errored > 0 && counts.transferring === 0) return 'danger';
    if (pct >= 100 && counts.transferring === 0 && counts.queued === 0) return 'ok';
    return 'accent';
  }

  function stateBadgeClass(st: string): string {
    if (st === 'completed') return 'badge-ok';
    if (st === 'transferring') return 'badge-accent';
    if (st === 'queued' || st === 'paused') return 'badge-warn';
    if (st === 'errored') return 'badge-danger';
    return '';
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

  function toggleFolder(key: string): void {
    if (collapsedFolders.has(key)) {
      collapsedFolders.delete(key);
    } else {
      collapsedFolders.add(key);
    }
  }

  function expandAll(): void {
    collapsedUsers.clear();
    collapsedFolders.clear();
  }

  function collapseAll(): void {
    collapsedUsers.clear();
    for (const ug of userGroups) {
      collapsedUsers.add(ug.username);
    }
  }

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

<section class="transfers-page" aria-label="Transfers">
  <div class="toolbar">
    <div class="seg-group" role="tablist" aria-label="Transfer direction">
      <button
        type="button"
        role="tab"
        class="seg-btn"
        class:active={direction === 'download'}
        aria-selected={direction === 'download'}
        onclick={() => (direction = 'download')}
      >
        Downloads
        <span class="seg-count tabular-nums">{transfersStore.downloads.length}</span>
      </button>
      <button
        type="button"
        role="tab"
        class="seg-btn"
        class:active={direction === 'upload'}
        aria-selected={direction === 'upload'}
        onclick={() => (direction = 'upload')}
      >
        Uploads
        <span class="seg-count tabular-nums">{transfersStore.uploads.length}</span>
      </button>
    </div>

    <div class="seg-group" role="group" aria-label="Transfer layout">
      <button
        type="button"
        class="seg-btn"
        class:active={viewMode === 'grouped'}
        onclick={() => (viewMode = 'grouped')}
      >
        Grouped
      </button>
      <button
        type="button"
        class="seg-btn"
        class:active={viewMode === 'flat'}
        onclick={() => (viewMode = 'flat')}
      >
        Flat
      </button>
    </div>

    <div class="seg-group" role="group" aria-label="Filter by state">
      {#each STATES as st (st)}
        {@const cnt = stateCounts[st] ?? 0}
        <button
          type="button"
          class="seg-btn"
          class:active={stateFilter === st}
          onclick={() => (stateFilter = st)}
        >
          <span>{st}</span>
          {#if cnt > 0}
            <span class="seg-count tabular-nums">{cnt}</span>
          {/if}
        </button>
      {/each}
    </div>

    <div class="spacer"></div>

    {#if viewMode === 'grouped' && userGroups.length > 0}
      <button type="button" class="btn btn-sm btn-ghost" onclick={expandAll}>Expand All</button>
      <button type="button" class="btn btn-sm btn-ghost" onclick={collapseAll}>Collapse All</button>
    {/if}

    <button
      type="button"
      class="btn btn-sm btn-ghost"
      onclick={() => transfersStore.clear(direction, ['completed'])}
    >
      Clear Completed
    </button>
    <button
      type="button"
      class="btn btn-sm btn-ghost"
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

  {#if transfersStore.loading && sourceList.length === 0}
    <LoadingState title="Loading {direction}s..." />
  {:else if viewMode === 'grouped'}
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
              <Search size={12} />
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
              class="user-header clickable"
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

              <div class="spacer"></div>

              <div class="group-progress">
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

              <span class="tabular-nums speed-col">{formatSpeed(ug.speedBps)}</span>

              <span class="row-actions">
                {#if userPausable.length > 0}
                  <button
                    type="button"
                    class="btn btn-sm"
                    title="Pause all for peer"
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
                    class="btn btn-sm"
                    title="Resume all for peer"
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
                    class="btn btn-sm"
                    title="Retry errored for peer"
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
                  class="btn btn-sm btn-danger"
                  title="Remove all for peer"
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
                  {@const folderCollapsed = collapsedFolders.has(fg.key)}
                  {@const folderPct = formatPercent(fg.bytesDone, fg.totalSize)}
                  {@const folderTone = progressTone(fg.counts, folderPct)}
                  {@const parts = folderParts(fg.folder)}
                  {@const folderPausable = idsForStates(fg.items, ['transferring', 'queued'])}
                  {@const folderResumable = idsForStates(fg.items, ['paused'])}
                  {@const folderRetryable = idsForStates(fg.items, ['errored'])}
                  <div class="folder-block">
                    <div
                      class="folder-header clickable"
                      role="button"
                      tabindex="0"
                      aria-expanded={!folderCollapsed}
                      onclick={() => toggleFolder(fg.key)}
                      onkeydown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault();
                          toggleFolder(fg.key);
                        }
                      }}
                    >
                      <span class="toggle-btn" aria-hidden="true">
                        {#if folderCollapsed}
                          <ChevronRight size={13} />
                        {:else}
                          <ChevronDown size={13} />
                        {/if}
                      </span>

                      <Folder size={13} />
                      <span class="folder-label" title={fg.folder}>
                        <strong class="folder-name">{parts.name}</strong>
                        {#if parts.parent}
                          <span class="folder-parent">{parts.parent}</span>
                        {/if}
                      </span>

                      <span class="meta tabular-nums">
                        {fg.items.length} file{fg.items.length === 1 ? '' : 's'}
                      </span>
                      <span class="badge">{formatCountSummary(fg.counts)}</span>

                      <div class="spacer"></div>

                      <div class="group-progress">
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

                      <span class="tabular-nums speed-col">{formatSpeed(fg.speedBps)}</span>

                      <span class="row-actions">
                        <button
                          type="button"
                          class="btn btn-sm"
                          title="Browse folder"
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
                            class="btn btn-sm"
                            title="Pause folder"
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
                            class="btn btn-sm"
                            title="Resume folder"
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
                            class="btn btn-sm"
                            title="Retry errored in folder"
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
                          class="btn btn-sm btn-danger"
                          title="Remove folder"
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
                      <table class="nested-table">
                        <tbody>
                          {#each fg.items as item (item.id)}
                            <tr>
                              <td class="col-file">{@render fileCell(item)}</td>
                              <td class="col-state">{@render stateCell(item)}</td>
                              <td class="col-prog">{@render progressCell(item)}</td>
                              <td class="col-speed">{@render speedCell(item)}</td>
                              <td class="col-act">{@render actionsCell(item)}</td>
                            </tr>
                          {/each}
                        </tbody>
                      </table>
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
        { key: 'file', label: 'File', width: '32%', cell: fileCell },
        { key: 'user', label: 'Peer', width: '12%', cell: userCell },
        { key: 'state', label: 'State', width: '12%', cell: stateCell },
        { key: 'progress', label: 'Progress', width: '26%', cell: progressCell },
        { key: 'speed', label: 'Speed', align: 'right', width: '10%', cell: speedCell },
        { key: 'actions', label: '', align: 'right', width: '90px', cell: actionsCell },
      ] satisfies Array<TableColumn<Snapshot>>}
      emptyText="No {direction}s matching filter"
    />
  {/if}
</section>

<style>
  .transfers-page {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
  }

  .row-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }

  .spacer {
    flex: 1;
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

  .user-header,
  .folder-header {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.5rem;
    padding: 0.45rem 0.625rem;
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

  .folders-list {
    display: flex;
    flex-direction: column;
  }

  .folder-block + .folder-block {
    border-top: 1px solid var(--color-border);
  }

  .folder-header {
    padding-left: 1.5rem;
    background-color: var(--color-surface);
    border-bottom: 1px solid var(--color-border);
  }

  .toggle-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 0.15rem;
    color: var(--color-text-muted);
  }

  .user-title {
    font-weight: 600;
  }

  .folder-label {
    display: inline-flex;
    align-items: baseline;
    gap: 0.45rem;
    min-width: 0;
    max-width: 30rem;
    overflow: hidden;
  }

  .folder-name {
    font-size: 12.5px;
    font-weight: 600;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .folder-parent {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--color-text-dim);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .meta {
    font-size: 11.5px;
    color: var(--color-text-muted);
  }

  .group-progress {
    width: 12rem;
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
  }

  .speed-col {
    width: 5.5rem;
    text-align: right;
    font-size: 12px;
    color: var(--color-text-muted);
  }

  .nested-table {
    width: 100%;
    border-collapse: collapse;
    table-layout: fixed;
    font-size: 12.5px;
  }

  .nested-table td {
    padding: 0.35rem 0.625rem;
    border-bottom: 1px solid var(--color-border);
    vertical-align: middle;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .nested-table tr:last-child td {
    border-bottom: none;
  }

  .nested-table tr:hover {
    background-color: var(--color-surface-hover);
  }

  .col-file {
    padding-left: 2.75rem !important;
    width: 44%;
  }

  .col-state {
    width: 12%;
  }

  .col-prog {
    width: 24%;
  }

  .col-speed {
    width: 10%;
    text-align: right;
  }

  .col-act {
    width: 10%;
    text-align: right;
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

  .progress-fill.tone-ok {
    background-color: var(--color-ok);
  }

  .progress-fill.tone-danger {
    background-color: var(--color-danger);
  }

  .progress-text {
    font-size: 11px;
    color: var(--color-text-muted);
  }
</style>
