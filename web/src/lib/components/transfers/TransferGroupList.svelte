<script lang="ts">
  import type { Snippet } from 'svelte';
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
  import EmptyState from '$lib/components/EmptyState.svelte';
  import TransferProgress from '$lib/components/transfers/TransferProgress.svelte';
  import type { Snapshot } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import type {
    TransferFolderGroup,
    TransferStateCounts,
    TransferUserGroup,
  } from '$lib/stores/transferGrouping';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';
  import { folderParts, formatBytes, formatPercent, formatSpeed } from '$lib/utils/format';

  interface Props {
    direction: 'download' | 'upload';
    stateFilter: string;
    userGroups: TransferUserGroup[];
    isUserCollapsed: (username: string) => boolean;
    isFolderCollapsed: (fg: TransferFolderGroup) => boolean;
    onToggleUser: (username: string) => void;
    onToggleFolder: (fg: TransferFolderGroup) => void;
    onShowAllStates: () => void;
    fileCell: Snippet<[Snapshot]>;
    stateCell: Snippet<[Snapshot]>;
    progressCell: Snippet<[Snapshot]>;
    speedCell: Snippet<[Snapshot]>;
    actionsCell: Snippet<[Snapshot]>;
  }

  let {
    direction,
    stateFilter,
    userGroups,
    isUserCollapsed,
    isFolderCollapsed,
    onToggleUser,
    onToggleFolder,
    onShowAllStates,
    fileCell,
    stateCell,
    progressCell,
    speedCell,
    actionsCell,
  }: Props = $props();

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

  function idsForStates(items: ReadonlyArray<Snapshot>, allowed: ReadonlyArray<string>): string[] {
    return items.filter((t) => allowed.includes(t.state)).map((t) => t.id);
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

<div class="grouped-wrap">
  {#if userGroups.length === 0}
    <EmptyState
      title="No {direction}s {stateFilter === 'all' ? 'yet' : `in "${stateFilter}"`}"
      hint={stateFilter !== 'all'
        ? 'Switch back to “all” to see transfers in other states.'
        : direction === 'download'
          ? 'Find files or folders in Search and queue them to see live progress here.'
          : 'Uploads appear here when remote peers request files from your shared directories.'}
    >
      {#snippet icon()}<ArrowDownUp size={28} />{/snippet}
      {#if stateFilter !== 'all'}
        <button type="button" class="btn btn-sm" onclick={onShowAllStates}>Show all</button>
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
    </EmptyState>
  {:else}
    {#each userGroups as ug (ug.username)}
      {@const userCollapsed = isUserCollapsed(ug.username)}
      {@const userPct = formatPercent(ug.bytesDone, ug.totalSize)}
      {@const userTone = progressTone(ug.counts, userPct)}
      {@const userItems = ug.folders.flatMap((f) => f.items)}
      {@const userPausable = idsForStates(userItems, ['transferring', 'queued'])}
      {@const userResumable = idsForStates(userItems, ['paused'])}
      {@const userRetryable = idsForStates(userItems, ['errored'])}
      <section class="group-card">
        <div class="transfer-grid group-user-header">
          <div class="group-left">
            <button
              type="button"
              class="group-toggle-btn"
              aria-expanded={!userCollapsed}
              aria-label={userCollapsed ? `Expand ${ug.username}` : `Collapse ${ug.username}`}
              onclick={() => onToggleUser(ug.username)}
            >
              {#if userCollapsed}
                <ChevronRight size={14} />
              {:else}
                <ChevronDown size={14} />
              {/if}
            </button>

            <button
              type="button"
              class="user-link user-title"
              onclick={() => void userInfoModal.open(ug.username)}
            >
              {ug.username}
            </button>

            <button
              type="button"
              class="group-summary-trigger"
              aria-expanded={!userCollapsed}
              onclick={() => onToggleUser(ug.username)}
            >
              <span class="meta tabular-nums">
                {ug.folders.length} folder{ug.folders.length === 1 ? '' : 's'} · {ug.fileCount}
                file{ug.fileCount === 1 ? '' : 's'}
              </span>
              <span class="badge">{formatCountSummary(ug.counts)}</span>
            </button>
          </div>

          <div class="col-prog">
            <TransferProgress
              pct={userPct}
              tone={userTone}
              label="{userPct.toFixed(0)}% ({formatBytes(ug.bytesDone)} / {formatBytes(
                ug.totalSize,
              )})"
            />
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
                onclick={() => void transfersStore.batchAction(direction, userPausable, 'pause')}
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
                onclick={() => void transfersStore.batchAction(direction, userResumable, 'resume')}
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
                onclick={() => void transfersStore.batchAction(direction, userRetryable, 'retry')}
              >
                <RotateCcw size={12} />
              </button>
            {/if}
            <button
              type="button"
              class="btn btn-sm btn-danger btn-icon"
              title="Remove all for peer"
              aria-label="Remove all for {ug.username}"
              onclick={() =>
                void transfersStore.batchAction(
                  direction,
                  userItems.map((i) => i.id),
                  'remove',
                  true,
                )}
            >
              <Trash2 size={12} />
            </button>
          </span>
        </div>

        {#if !userCollapsed}
          <div class="group-folders-list">
            {#each ug.folders as fg (fg.key)}
              {@const folderCollapsed = isFolderCollapsed(fg)}
              {@const folderPct = formatPercent(fg.bytesDone, fg.totalSize)}
              {@const folderTone = progressTone(fg.counts, folderPct)}
              {@const parts = folderParts(fg.folder)}
              {@const folderPausable = idsForStates(fg.items, ['transferring', 'queued'])}
              {@const folderResumable = idsForStates(fg.items, ['paused'])}
              {@const folderRetryable = idsForStates(fg.items, ['errored'])}
              <div class="group-folder-block">
                <div class="transfer-grid folder-header group-folder-header">
                  <button
                    type="button"
                    class="group-summary-trigger group-left"
                    aria-expanded={!folderCollapsed}
                    onclick={() => onToggleFolder(fg)}
                  >
                    <span class="group-toggle-btn" aria-hidden="true">
                      {#if folderCollapsed}
                        <ChevronRight size={13} />
                      {:else}
                        <ChevronDown size={13} />
                      {/if}
                    </span>

                    <span class="group-folder-icon" aria-hidden="true">
                      <Folder size={13} />
                    </span>
                    <span class="group-folder-label" title={fg.folder}>
                      <strong class="group-folder-name">{parts.name}</strong>
                      {#if parts.parent}
                        <span class="group-folder-parent folder-parent-mono">{parts.parent}</span>
                      {/if}
                    </span>

                    <span class="group-folder-meta tabular-nums">
                      <span class="meta">
                        {fg.items.length} file{fg.items.length === 1 ? '' : 's'}
                      </span>
                      <span class="badge">{formatCountSummary(fg.counts)}</span>
                    </span>
                  </button>

                  <div class="col-prog">
                    <TransferProgress
                      pct={folderPct}
                      tone={folderTone}
                      label="{folderPct.toFixed(0)}% ({formatBytes(fg.bytesDone)} / {formatBytes(
                        fg.totalSize,
                      )})"
                    />
                  </div>

                  <span class="col-speed tabular-nums speed-col" class:muted={fg.speedBps === 0}>
                    {fg.speedBps > 0 ? formatSpeed(fg.speedBps) : '—'}
                  </span>

                  <span class="col-act row-actions">
                    <button
                      type="button"
                      class="btn btn-sm btn-ghost btn-icon"
                      title="Browse folder"
                      aria-label="Browse folder"
                      onclick={() =>
                        router.navigate('browse', {
                          user: fg.username,
                          ...(fg.folder !== '(root)' ? { path: fg.folder } : {}),
                        })}
                    >
                      <FolderSearch size={12} />
                    </button>
                    {#if folderPausable.length > 0}
                      <button
                        type="button"
                        class="btn btn-sm btn-ghost btn-icon"
                        title="Pause folder"
                        aria-label="Pause folder"
                        onclick={() =>
                          void transfersStore.batchAction(direction, folderPausable, 'pause')}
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
                        onclick={() =>
                          void transfersStore.batchAction(direction, folderResumable, 'resume')}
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
                        onclick={() =>
                          void transfersStore.batchAction(direction, folderRetryable, 'retry')}
                      >
                        <RotateCcw size={12} />
                      </button>
                    {/if}
                    <button
                      type="button"
                      class="btn btn-sm btn-danger btn-icon"
                      title="Remove folder"
                      aria-label="Remove folder"
                      onclick={() =>
                        void transfersStore.batchAction(
                          direction,
                          fg.items.map((i) => i.id),
                          'remove',
                          true,
                        )}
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

<style>
  .grouped-wrap {
    flex: 1;
    min-height: 0;
    overflow: auto;
    padding: 0.625rem 0.875rem;
    display: flex;
    flex-direction: column;
    gap: 0.625rem;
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

  .row-actions {
    display: inline-flex;
    align-items: center;
    justify-content: flex-end;
    gap: 0.25rem;
  }

  .folder-header {
    padding-left: 1.35rem;
  }

  .file-rows {
    display: flex;
    flex-direction: column;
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

  .user-title {
    font-weight: 600;
    flex-shrink: 0;
  }

  .folder-parent-mono {
    max-width: 14rem;
    font-family: var(--font-mono);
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
    .group-user-header .col-prog {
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
