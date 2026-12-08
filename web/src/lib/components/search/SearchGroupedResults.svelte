<script lang="ts">
  import {
    ChevronDown,
    ChevronRight,
    Download,
    Folder,
    FolderDown,
    FolderSearch,
    RotateCcw,
    Search as SearchIcon,
  } from '@lucide/svelte';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import type {
    SearchFolderGroupDto,
    SearchHitDto,
    SearchSessionDto,
    SearchUserGroupDto,
  } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';
  import {
    folderParts,
    formatAudioQuality,
    formatBytes,
    formatDuration,
    formatSpeed,
  } from '$lib/utils/format';

  interface Props {
    activeSession: SearchSessionDto;
    userGroups: SearchUserGroupDto[];
    loading: boolean;
    hasActiveFilters: boolean;
    isUserCollapsed: (username: string) => boolean;
    isFolderCollapsed: (ug: SearchUserGroupDto, key: string) => boolean;
    folderGroupKey: (username: string, dir: string) => string;
    onToggleUser: (username: string) => void;
    onToggleFolder: (ug: SearchUserGroupDto, key: string) => void;
    onClearFilters: () => void;
    onDownloadHit: (hit: SearchHitDto) => void;
    onOpenFolderModal: (username: string, fg: SearchFolderGroupDto) => void;
    onPointerHoverChange: (hovering: boolean) => void;
    onScrollTopChange: (atTop: boolean) => void;
  }

  let {
    activeSession,
    userGroups,
    loading,
    hasActiveFilters,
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
  }: Props = $props();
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
  <div class="grouped-wrap" onscroll={(e) => onScrollTopChange(e.currentTarget.scrollTop <= 4)}>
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
        <section class="group-card">
          <div class="user-header group-user-header">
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

            {#if ug.is_buddy}
              <span class="badge badge-accent">Buddy</span>
            {/if}
            {#if ug.slot_available}
              <span class="badge badge-ok">Free</span>
            {:else}
              <span class="badge badge-warn tabular-nums">Q:{ug.queue_len}</span>
            {/if}

            <button
              type="button"
              class="group-summary-trigger"
              aria-expanded={!userCollapsed}
              onclick={() => onToggleUser(ug.username)}
            >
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
            </button>

            <button
              type="button"
              class="btn btn-sm btn-ghost"
              title="Browse user shares"
              onclick={() => router.navigate('browse', { user: ug.username })}
            >
              <FolderSearch size={12} />
              Browse
            </button>
          </div>

          {#if !userCollapsed}
            <div class="group-folders-list">
              {#each ug.folders ?? [] as fg (fg.dir)}
                {@const fKey = folderGroupKey(ug.username, fg.dir)}
                {@const folderCollapsed = isFolderCollapsed(ug, fKey)}
                {@const parts = folderParts(fg.dir)}
                {@const folderQual = formatAudioQuality(fg)}
                <div class="group-folder-block">
                  <div class="folder-header group-folder-header">
                    <button
                      type="button"
                      class="group-summary-trigger folder-trigger"
                      aria-expanded={!folderCollapsed}
                      onclick={() => onToggleFolder(ug, fKey)}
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
                      <span class="group-folder-label" title={fg.dir || '(root)'}>
                        <strong class="group-folder-name">{parts.name}</strong>
                        {#if parts.parent}
                          <span class="group-folder-parent folder-parent-mono">{parts.parent}</span>
                        {/if}
                      </span>

                      <span class="group-folder-meta tabular-nums">
                        {#if folderQual}
                          <span class="folder-qual">{folderQual}</span>
                          <span class="group-meta-sep" aria-hidden="true">·</span>
                        {/if}
                        {#if fg.has_log}
                          <span class="badge badge-ok" title="Folder contains a .log file"
                            >.log</span
                          >
                          <span class="group-meta-sep" aria-hidden="true">·</span>
                        {/if}
                        {#if fg.has_mixed_formats}
                          <span
                            class="badge badge-warn"
                            title="Folder contains multiple audio formats (e.g. FLAC + MP3)"
                            >Mixed</span
                          >
                          <span class="group-meta-sep" aria-hidden="true">·</span>
                        {/if}
                        <span class="muted">
                          {fg.file_count} file{fg.file_count === 1 ? '' : 's'} ·{' '}
                          {formatBytes(fg.total_size)}
                        </span>
                      </span>
                    </button>

                    <span class="row-actions">
                      <button
                        type="button"
                        class="btn btn-sm btn-accent-soft"
                        title="Inspect folder contents and pick files to download"
                        onclick={() => onOpenFolderModal(ug.username, fg)}
                      >
                        <FolderDown size={12} />
                        Download Folder
                      </button>
                      <button
                        type="button"
                        class="btn btn-sm btn-ghost btn-icon"
                        title="Browse folder"
                        aria-label="Browse folder"
                        onclick={() =>
                          router.navigate('browse', { user: ug.username, path: fg.dir })}
                      >
                        <FolderSearch size={13} />
                      </button>
                    </span>
                  </div>

                  {#if !folderCollapsed}
                    <table class="nested-table">
                      <tbody>
                        {#each fg.files ?? [] as hit, idx (`${hit.virt_path}\0${idx}`)}
                          <tr ondblclick={() => onDownloadHit(hit)}>
                            <td class="col-file" title={hit.virt_path}>
                              <span class="search-file-cell">
                                <FileTypeIcon ext={hit.ext} name={hit.filename} />
                                <span class="search-file-name">{hit.filename}</span>
                              </span>
                            </td>
                            <td class="col-qual tabular-nums">{formatAudioQuality(hit)}</td>
                            <td class="col-size tabular-nums">{formatBytes(hit.size)}</td>
                            <td class="col-dur tabular-nums">{formatDuration(hit.duration)}</td>
                            <td class="col-act">
                              <button
                                type="button"
                                class="btn btn-sm btn-ghost btn-icon row-dl-btn"
                                title="Download file"
                                aria-label="Download {hit.filename}"
                                onclick={() => onDownloadHit(hit)}
                              >
                                <Download size={13} />
                              </button>
                            </td>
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
</section>

<style>
  .muted {
    color: var(--color-text-muted);
    font-size: 12px;
  }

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

  .user-header {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
    padding: 0.45rem 0.625rem;
  }

  .folder-header {
    display: flex;
    flex-wrap: nowrap;
    align-items: center;
    gap: 0.5rem;
    padding: 0.45rem 0.625rem 0.45rem 1.35rem;
  }

  .folder-trigger {
    flex-wrap: wrap;
  }

  .summary-spacer {
    flex: 1;
  }

  .user-title {
    font-weight: 600;
  }

  .folder-qual {
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--color-text-muted);
  }

  .folder-parent-mono {
    max-width: 18rem;
    font-family: var(--font-mono);
  }

  .search-file-cell {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    min-width: 0;
    max-width: 100%;
  }

  .search-file-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .row-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    flex-shrink: 0;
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

  @media (max-width: 820px) {
    .folder-header {
      flex-wrap: wrap;
      padding-left: 0.75rem;
    }
  }
</style>
