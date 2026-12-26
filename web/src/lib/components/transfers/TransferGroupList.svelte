<script lang="ts">
  import { ScrollState } from 'runed';
  import type { Snippet } from 'svelte';
  import ArrowDownUp from '@lucide/svelte/icons/arrow-down-up';
  import FolderSearch from '@lucide/svelte/icons/folder-search';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Pause from '@lucide/svelte/icons/pause';
  import Play from '@lucide/svelte/icons/play';
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
  import Search from '@lucide/svelte/icons/search';
  import Trash2 from '@lucide/svelte/icons/trash-2';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import FolderGroupBlock from '$lib/components/FolderGroupBlock.svelte';
  import TransferProgress from '$lib/components/transfers/TransferProgress.svelte';
  import UserGroupCard from '$lib/components/UserGroupCard.svelte';
  import type { TransferDto } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import type {
    TransferFolderGroup,
    TransferStateCounts,
    TransferUserGroup,
  } from '$lib/stores/transferGrouping';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { createScrollMemory } from '$lib/stores/viewState.svelte';
  import { formatBytes, formatPercent, formatSpeed } from '$lib/utils/format';

  interface Props {
    direction: 'download' | 'upload';
    stateFilter: string;
    userGroups: TransferUserGroup[];
    isUserCollapsed: (username: string) => boolean;
    isFolderCollapsed: (fg: TransferFolderGroup) => boolean;
    onToggleUser: (username: string) => void;
    onToggleFolder: (fg: TransferFolderGroup) => void;
    onShowAllStates: () => void;
    fileCell: Snippet<[TransferDto]>;
    stateCell: Snippet<[TransferDto]>;
    progressCell: Snippet<[TransferDto]>;
    speedCell: Snippet<[TransferDto]>;
    actionsCell: Snippet<[TransferDto]>;
    scrollKey?: string;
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
    scrollKey = '',
  }: Props = $props();

  let wrapEl = $state<HTMLDivElement | null>(null);
  const scrollMem = createScrollMemory();

  new ScrollState({
    element: () => wrapEl,
    onScroll: () => {
      scrollMem.save(scrollKey, wrapEl);
    },
  });

  $effect(() => {
    scrollMem.sync(wrapEl, scrollKey, userGroups.length > 0);
  });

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

  function idsForStates(
    items: ReadonlyArray<TransferDto>,
    allowed: ReadonlyArray<string>,
  ): string[] {
    return items.filter((t) => allowed.includes(t.state)).map((t) => t.id);
  }

  function formatCountSummary(c: TransferStateCounts): string {
    const parts: string[] = [];
    if (c.transferring > 0) parts.push(`${c.transferring} active`);
    if (c.queued > 0) parts.push(`${c.queued} queued`);
    if (c.paused > 0) parts.push(`${c.paused} paused`);
    if (c.completed > 0) parts.push(`${c.completed} done`);
    return parts.join(' · ');
  }
</script>

<div class="grouped-wrap" bind:this={wrapEl}>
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
      <UserGroupCard
        username={ug.username}
        collapsed={userCollapsed}
        headerClass="transfer-grid group-user-header"
        leftClass="group-left"
        onToggle={() => onToggleUser(ug.username)}
      >
        {#snippet summary()}
          <span class="meta tabular-nums">
            {ug.folders.length} folder{ug.folders.length === 1 ? '' : 's'} · {ug.fileCount}
            file{ug.fileCount === 1 ? '' : 's'}
          </span>
          <span class="badge">{formatCountSummary(ug.counts)}</span>
          {#if ug.counts.errored > 0}
            <span class="badge badge-danger tabular-nums" title="Errored transfers for peer">
              {ug.counts.errored} error{ug.counts.errored === 1 ? '' : 's'}
            </span>
          {/if}
        {/snippet}

        {#snippet extra()}
          <div class="col-prog">
            <TransferProgress
              pct={userPct}
              tone={userTone}
              label="{userPct.toFixed(0)}% ({formatBytes(ug.bytesDone)} / {formatBytes(
                ug.totalSize,
              )})"
            />
          </div>

          <span class="col-speed tabular-nums speed-col" class:dim={ug.speedBps === 0}>
            {ug.speedBps > 0 ? formatSpeed(ug.speedBps) : '—'}
          </span>

          {@const userAllIds = userItems.map((i) => i.id)}
          {@const userBusy = transfersStore.anyBusy(userAllIds)}
          <span class="col-act row-actions">
            {#if userPausable.length > 0}
              <button
                type="button"
                class="btn btn-sm btn-ghost btn-icon"
                disabled={transfersStore.anyBusy(userPausable)}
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
                disabled={transfersStore.anyBusy(userResumable)}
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
                disabled={transfersStore.anyBusy(userRetryable)}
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
              disabled={userBusy}
              title="Remove all for peer"
              aria-label="Remove all for {ug.username}"
              onclick={() => void transfersStore.batchAction(direction, userAllIds, 'remove', true)}
            >
              {#if userBusy}
                <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
              {:else}
                <Trash2 size={12} />
              {/if}
            </button>
          </span>
        {/snippet}

        {#each ug.folders as fg (fg.key)}
          {@const folderCollapsed = isFolderCollapsed(fg)}
          {@const folderPct = formatPercent(fg.bytesDone, fg.totalSize)}
          {@const folderTone = progressTone(fg.counts, folderPct)}
          {@const folderPausable = idsForStates(fg.items, ['transferring', 'queued'])}
          {@const folderResumable = idsForStates(fg.items, ['paused'])}
          {@const folderRetryable = idsForStates(fg.items, ['errored'])}
          <FolderGroupBlock
            dir={fg.folder}
            collapsed={folderCollapsed}
            headerClass="transfer-grid tf-folder-header group-folder-header"
            triggerClass="group-summary-trigger group-left"
            onToggle={() => onToggleFolder(fg)}
          >
            {#snippet meta()}
              <span class="meta">
                {fg.items.length} file{fg.items.length === 1 ? '' : 's'}
              </span>
              <span class="badge">{formatCountSummary(fg.counts)}</span>
              {#if fg.counts.errored > 0}
                <span class="badge badge-danger tabular-nums" title="Errored transfers in folder">
                  {fg.counts.errored} error{fg.counts.errored === 1 ? '' : 's'}
                </span>
              {/if}
            {/snippet}

            {#snippet extra()}
              <div class="col-prog">
                <TransferProgress
                  pct={folderPct}
                  tone={folderTone}
                  label="{folderPct.toFixed(0)}% ({formatBytes(fg.bytesDone)} / {formatBytes(
                    fg.totalSize,
                  )})"
                />
              </div>

              <span class="col-speed tabular-nums speed-col" class:dim={fg.speedBps === 0}>
                {fg.speedBps > 0 ? formatSpeed(fg.speedBps) : '—'}
              </span>

              {@const folderAllIds = fg.items.map((i) => i.id)}
              {@const folderBusy = transfersStore.anyBusy(folderAllIds)}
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
                    disabled={transfersStore.anyBusy(folderPausable)}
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
                    disabled={transfersStore.anyBusy(folderResumable)}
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
                    disabled={transfersStore.anyBusy(folderRetryable)}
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
                  disabled={folderBusy}
                  title="Remove folder"
                  aria-label="Remove folder"
                  onclick={() =>
                    void transfersStore.batchAction(direction, folderAllIds, 'remove', true)}
                >
                  {#if folderBusy}
                    <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
                  {:else}
                    <Trash2 size={12} />
                  {/if}
                </button>
              </span>
            {/snippet}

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
          </FolderGroupBlock>
        {/each}
      </UserGroupCard>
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
  :global(.transfer-grid) {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 7rem 12.5rem 5.5rem 7.25rem;
    align-items: center;
    gap: 0.5rem;
    padding: 0.45rem 0.625rem;
  }

  :global(.transfer-grid .group-left) {
    grid-column: 1 / 3;
    display: flex;
    align-items: center;
    gap: 0.45rem;
    min-width: 0;
  }

  :global(.tf-folder-header) {
    padding-left: 1.35rem;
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

  .file-rows {
    display: flex;
    flex-direction: column;
  }

  .file-row {
    padding-top: 0.35rem;
    padding-bottom: 0.35rem;
    border-bottom: 1px solid var(--color-border);
    font-size: 12.5px;
    transition: background-color var(--dur-fast) var(--ease-out);
  }

  .file-row:last-child {
    border-bottom: none;
  }

  .file-row:hover {
    background-color: var(--color-surface-hover);
  }

  .meta {
    font-size: 11.5px;
    color: var(--color-text-muted);
    white-space: nowrap;
  }

  .dim {
    color: var(--color-text-dim);
  }

  .speed-col {
    font-size: 12px;
    color: var(--color-text-muted);
  }

  @media (max-width: 820px) {
    :global(.transfer-grid) {
      grid-template-columns: minmax(0, 1fr) auto auto;
      gap: 0.35rem 0.5rem;
    }

    :global(.transfer-grid .group-left) {
      grid-column: 1 / -1;
      flex-wrap: wrap;
    }

    :global(.tf-folder-header) {
      padding-left: 0.75rem;
    }

    .col-file {
      grid-column: 1 / -1;
      padding-left: 1.15rem;
    }

    .col-state {
      grid-column: 1;
      padding-left: 1.15rem;
    }

    :global(.tf-folder-header .col-prog),
    :global(.group-user-header .col-prog) {
      grid-column: 1 / 3;
    }

    .col-prog {
      grid-column: 2;
      min-width: 7rem;
    }

    .col-speed {
      display: none;
    }

    .col-act {
      grid-column: 3;
    }
  }
</style>
