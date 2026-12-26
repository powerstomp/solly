<script lang="ts">
  import { ScrollState } from 'runed';
  import Download from '@lucide/svelte/icons/download';
  import FolderDown from '@lucide/svelte/icons/folder-down';
  import FolderSearch from '@lucide/svelte/icons/folder-search';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Lock from '@lucide/svelte/icons/lock';
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
  import SearchIcon from '@lucide/svelte/icons/search';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import FilenameText from '$lib/components/FilenameText.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import FolderGroupBlock from '$lib/components/FolderGroupBlock.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import UserGroupCard from '$lib/components/UserGroupCard.svelte';
  import type {
    SearchFolderFileDto,
    SearchFolderGroupDto,
    SearchSessionDto,
    SearchUserGroupDto,
  } from '$lib/api/generated/types.gen';
  import { layout } from '$lib/stores/layout.svelte';
  import { router } from '$lib/stores/router.svelte';
  import { buildSearchFolderNodes, suggestedNestedDestSubdir } from '$lib/stores/searchFolderTree';
  import { createScrollMemory } from '$lib/stores/viewState.svelte';
  import { formatAudioQuality, formatBytes, formatDuration, formatSpeed } from '$lib/utils/format';

  interface Props {
    activeSession: SearchSessionDto;
    userGroups: SearchUserGroupDto[];
    loading: boolean;
    hasActiveFilters: boolean;
    downloadingHits?: ReadonlySet<string>;
    isUserCollapsed: (username: string) => boolean;
    isFolderCollapsed: (ug: SearchUserGroupDto, key: string) => boolean;
    folderGroupKey: (username: string, dir: string) => string;
    onToggleUser: (username: string) => void;
    onToggleFolder: (ug: SearchUserGroupDto, key: string) => void;
    onClearFilters: () => void;
    onDownloadHit: (username: string, hit: SearchFolderFileDto) => void;
    onOpenFolderModal: (
      username: string,
      fg: SearchFolderGroupDto,
      opts?: { childFolders?: SearchFolderGroupDto[]; initialDestSubdir?: string },
    ) => void;
    onPointerHoverChange: (hovering: boolean) => void;
    onScrollTopChange: (atTop: boolean) => void;
    scrollKey?: string;
  }

  let {
    activeSession,
    userGroups,
    loading,
    hasActiveFilters,
    downloadingHits,
    isUserCollapsed,
    isFolderCollapsed,
    folderGroupKey,
    onToggleUser,
    onToggleFolder,
    onClearFilters,
    onDownloadHit,
    onOpenFolderModal,
    onPointerHoverChange,
    onScrollTopChange,
    scrollKey = '',
  }: Props = $props();

  let wrapEl = $state<HTMLDivElement | null>(null);
  const scrollMem = createScrollMemory((top) => onScrollTopChange(top <= 4));

  const scroll = new ScrollState({
    element: () => wrapEl,
    offset: { top: 4 },
    onScroll: () => {
      scrollMem.save(scrollKey, wrapEl);
      onScrollTopChange(scroll.arrived.top);
    },
  });

  $effect(() => {
    scrollMem.sync(wrapEl, scrollKey, userGroups.length > 0);
  });
</script>

<section
  class="results-stage"
  aria-label="Grouped search results"
  onpointerenter={() => onPointerHoverChange(true)}
  onpointerleave={() => onPointerHoverChange(false)}
>
  {#if loading && userGroups.length > 0}
    <div class="loading-bar" aria-hidden="true"></div>
  {/if}
  <div class="grouped-wrap" bind:this={wrapEl}>
    {#if userGroups.length === 0}
      {#if loading}
        <LoadingState
          title="Loading results..."
          hint="Querying local index & Soulseek peers for matching files."
        />
      {:else if !activeSession.idle}
        <LoadingState
          title="Searching peers for “{activeSession.query}”..."
          hint="Waiting for peers on the Soulseek network to respond."
        />
      {:else if hasActiveFilters}
        <EmptyState
          title="No matching results"
          hint="Try loosening or clearing your active filters."
        >
          {#snippet icon()}<SearchIcon size={26} />{/snippet}
          <button type="button" class="btn btn-sm" onclick={onClearFilters}>
            <RotateCcw size={12} />
            Clear filters
          </button>
        </EmptyState>
      {:else}
        <EmptyState
          title="No results found"
          hint="No peers returned files matching “{activeSession.query}”."
        >
          {#snippet icon()}<SearchIcon size={26} />{/snippet}
        </EmptyState>
      {/if}
    {:else}
      {#each userGroups as ug (ug.username)}
        {@const userCollapsed = isUserCollapsed(ug.username)}
        <UserGroupCard
          username={ug.username}
          collapsed={userCollapsed}
          preferred={Boolean(ug.is_preferred)}
          onToggle={() => onToggleUser(ug.username)}
        >
          {#snippet badges()}
            {#if ug.is_buddy}
              <span class="badge badge-accent">Buddy</span>
            {/if}
            {#if ug.slot_available}
              <span class="badge badge-ok">Free</span>
            {:else}
              <span class="badge badge-warn tabular-nums">Q:{ug.queue_len}</span>
            {/if}
          {/snippet}

          {#snippet summary()}
            <span class="muted tabular-nums">
              {ug.country ? `${ug.country} · ` : ''}{formatSpeed(ug.upload_speed)}
            </span>
            {#if userCollapsed}
              <span class="muted tabular-nums">· {formatAudioQuality(ug)}</span>
            {/if}
            <span class="summary-spacer"></span>
            {#if ug.folder_count > 1 || userCollapsed}
              <span class="muted tabular-nums">
                {ug.folder_count} folder{ug.folder_count === 1 ? '' : 's'} · {ug.file_count}
                file{ug.file_count === 1 ? '' : 's'} · {formatBytes(ug.total_size)}
              </span>
            {/if}
          {/snippet}

          {#snippet extra()}
            <button
              type="button"
              class="btn btn-sm btn-ghost"
              class:btn-icon={layout.isMobile}
              title="Browse user shares"
              aria-label="Browse shares for {ug.username}"
              onclick={() => router.navigate('browse', { user: ug.username })}
            >
              <FolderSearch size={13} />
              {#if !layout.isMobile}
                Browse
              {/if}
            </button>
          {/snippet}

          {#each buildSearchFolderNodes(ug.folders ?? []) as node (node.folder.dir)}
            {@const fg = node.folder}
            {@const fKey = folderGroupKey(ug.username, fg.dir)}
            {@const folderCollapsed = isFolderCollapsed(ug, fKey)}
            {@const folderQual = formatAudioQuality(fg)}
            {@const nestedDestSubdir = suggestedNestedDestSubdir(node.rootParentDir, fg.dir)}
            <FolderGroupBlock
              dir={fg.dir}
              displayDir={node.relativePath || fg.dir}
              depth={node.depth}
              collapsed={folderCollapsed}
              preferred={Boolean(fg.is_preferred)}
              triggerClass="group-summary-trigger folder-trigger"
              onToggle={() => onToggleFolder(ug, fKey)}
            >
              {#snippet meta()}
                {#if fg.is_preferred}
                  <span class="badge badge-accent" title="Matches your ranking highlight cutoff">
                    Match
                  </span>
                  <span class="group-meta-sep" aria-hidden="true">·</span>
                {/if}
                {#if folderQual}
                  <span class="folder-qual">{folderQual}</span>
                  <span class="group-meta-sep" aria-hidden="true">·</span>
                {/if}
                {#if fg.is_private}
                  <span class="badge" title="Private / buddy-only folder">
                    <Lock size={10} />
                    Private
                  </span>
                  <span class="group-meta-sep" aria-hidden="true">·</span>
                {/if}
                {#if fg.has_log}
                  <span class="badge badge-ok" title="Folder contains a .log file">.log</span>
                  <span class="group-meta-sep" aria-hidden="true">·</span>
                {/if}
                {#if fg.has_mixed_formats}
                  <span
                    class="badge badge-warn"
                    title="Folder contains multiple audio formats (e.g. FLAC + MP3)"
                  >
                    Mixed
                  </span>
                  <span class="group-meta-sep" aria-hidden="true">·</span>
                {/if}
                {#if node.descendants.length > 0}
                  <span
                    class="badge"
                    title="Includes {node.descendants.length} matched subfolder(s)"
                  >
                    +{node.descendants.length} sub
                  </span>
                  <span class="group-meta-sep" aria-hidden="true">·</span>
                {/if}
                <span class="muted">
                  {fg.file_count} file{fg.file_count === 1 ? '' : 's'} · {formatBytes(
                    fg.total_size,
                  )}
                </span>
              {/snippet}

              {#snippet extra()}
                <span class="row-actions">
                  <button
                    type="button"
                    class="btn btn-sm btn-accent-soft"
                    title="Inspect folder contents and pick files to download"
                    onclick={() =>
                      onOpenFolderModal(ug.username, fg, {
                        childFolders: node.descendants,
                        initialDestSubdir: nestedDestSubdir,
                      })}
                  >
                    <FolderDown size={13} />
                    {layout.isMobile ? 'Folder' : 'Download Folder'}
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm btn-ghost btn-icon"
                    title="Browse folder"
                    aria-label="Browse folder"
                    onclick={() => router.navigate('browse', { user: ug.username, path: fg.dir })}
                  >
                    <FolderSearch size={13} />
                  </button>
                </span>
              {/snippet}

              {#if layout.isMobile}
                <div class="mobile-file-list">
                  {#each fg.files ?? [] as hit, idx (`${hit.virt_path}\0${idx}`)}
                    <div class="mobile-file-row" class:preferred-match={hit.is_preferred}>
                      <div class="mobile-file-info">
                        <span class="search-file-cell">
                          <FileTypeIcon ext={hit.ext} name={hit.filename} />
                          <span class="mobile-file-name"><FilenameText name={hit.filename} /></span>
                          {#if hit.is_private && !fg.is_private}
                            <span class="badge" title="Private / buddy-only share">
                              <Lock size={10} />
                            </span>
                          {/if}
                        </span>
                        <span class="muted tabular-nums">
                          {formatAudioQuality(hit)} · {formatBytes(hit.size)} · {formatDuration(
                            hit.duration,
                          )}
                        </span>
                      </div>
                      <button
                        type="button"
                        class="btn btn-sm btn-accent-soft btn-icon"
                        disabled={downloadingHits?.has(`${ug.username}\0${hit.virt_path}`) ?? false}
                        title="Download file"
                        aria-label="Download {hit.filename}"
                        onclick={() => onDownloadHit(ug.username, hit)}
                      >
                        {#if downloadingHits?.has(`${ug.username}\0${hit.virt_path}`)}
                          <span class="spin" aria-hidden="true"><LoaderCircle size={14} /></span>
                        {:else}
                          <Download size={14} />
                        {/if}
                      </button>
                    </div>
                  {/each}
                </div>
              {:else}
                <table class="nested-table">
                  <tbody>
                    {#each fg.files ?? [] as hit, idx (`${hit.virt_path}\0${idx}`)}
                      {@const busy =
                        downloadingHits?.has(`${ug.username}\0${hit.virt_path}`) ?? false}
                      <tr
                        class:preferred-match={hit.is_preferred}
                        ondblclick={() => onDownloadHit(ug.username, hit)}
                      >
                        <td class="col-file" title={hit.virt_path}>
                          <span class="search-file-cell">
                            <FileTypeIcon ext={hit.ext} name={hit.filename} />
                            <span class="search-file-name"
                              ><FilenameText name={hit.filename} /></span
                            >
                            {#if hit.is_private && !fg.is_private}
                              <span class="badge" title="Private / buddy-only share">
                                <Lock size={10} />
                              </span>
                            {/if}
                          </span>
                        </td>
                        <td class="col-qual tabular-nums">{formatAudioQuality(hit)}</td>
                        <td class="col-size tabular-nums">{formatBytes(hit.size)}</td>
                        <td class="col-dur tabular-nums">{formatDuration(hit.duration)}</td>
                        <td class="col-act">
                          <button
                            type="button"
                            class="btn btn-sm btn-ghost btn-icon row-dl-btn"
                            disabled={busy}
                            title="Download file"
                            aria-label="Download {hit.filename}"
                            onclick={() => onDownloadHit(ug.username, hit)}
                          >
                            {#if busy}
                              <span class="spin" aria-hidden="true"><LoaderCircle size={13} /></span
                              >
                            {:else}
                              <Download size={13} />
                            {/if}
                          </button>
                        </td>
                      </tr>
                    {/each}
                  </tbody>
                </table>
              {/if}
            </FolderGroupBlock>
          {/each}
        </UserGroupCard>
      {/each}
    {/if}
  </div>
</section>

<style>
  .results-stage {
    position: relative;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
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

  :global(.folder-trigger) {
    flex-wrap: wrap;
  }

  .summary-spacer {
    flex: 1;
  }

  .folder-qual {
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--color-text-muted);
  }

  .search-file-cell {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    min-width: 0;
    max-width: 100%;
  }

  .search-file-name {
    display: inline-flex;
    min-width: 0;
  }

  .row-dl-btn {
    color: var(--color-accent);
  }

  tr:hover .row-dl-btn,
  .row-dl-btn:hover {
    background-color: var(--color-accent-soft);
    border-color: var(--color-accent-border);
    color: var(--color-accent);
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
    width: 56%;
  }

  .col-qual {
    width: 18%;
  }

  .col-size {
    width: 10%;
    text-align: right;
  }

  .col-dur {
    width: 8%;
    text-align: right;
  }

  .col-act {
    width: 8%;
    text-align: right;
  }

  .mobile-file-list {
    display: flex;
    flex-direction: column;
  }

  .mobile-file-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
    padding: 0.55rem 0.75rem;
    border-bottom: 1px solid var(--color-border);
  }

  .mobile-file-row:last-child {
    border-bottom: none;
  }

  .mobile-file-info {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    min-width: 0;
    flex: 1;
  }

  .mobile-file-name {
    font-size: 13px;
    font-weight: 500;
    display: inline-flex;
    min-width: 0;
  }
</style>
