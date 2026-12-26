<script lang="ts">
  import Download from '@lucide/svelte/icons/download';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Lock from '@lucide/svelte/icons/lock';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import FilenameText from '$lib/components/FilenameText.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import type { BrowseSearchHitDto, RemoteFileDto } from '$lib/api/generated/types.gen';
  import { formatAudioQuality, formatBytes, formatDuration } from '$lib/utils/format';

  interface Props {
    treeSearchQuery: string;
    searchMatches: BrowseSearchHitDto[];
    searchLoading: boolean;
    searchError?: unknown;
    currentPath: string;
    currentFolderName: string;
    files: RemoteFileDto[];
    currentFolderBytes: number;
    childrenLoading: boolean;
    hasTreeRows: boolean;
    downloadingKeys?: ReadonlySet<string>;
    onOpenSearchFolder: (folderPath: string) => void;
    onDownloadSearchHit: (hit: BrowseSearchHitDto) => void;
    onDownloadFile: (file: RemoteFileDto) => void;
    onRetrySearch?: () => void;
  }

  let {
    treeSearchQuery,
    searchMatches,
    searchLoading,
    searchError,
    currentPath,
    currentFolderName,
    files,
    currentFolderBytes,
    childrenLoading,
    hasTreeRows,
    downloadingKeys,
    onOpenSearchFolder,
    onDownloadSearchHit,
    onDownloadFile,
    onRetrySearch,
  }: Props = $props();
</script>

<div class="files-pane">
  {#if treeSearchQuery}
    <div class="files-head">
      <span class="files-folder-name">Search: "{treeSearchQuery}"</span>
      <span class="muted tabular-nums">
        {searchMatches.length} match{searchMatches.length === 1 ? '' : 'es'}
      </span>
    </div>

    {#snippet matchFileCell(m: BrowseSearchHitDto)}
      <span class="browse-file-cell" title="{m.dir}\{m.file.filename}">
        <FileTypeIcon ext={m.file.ext} name={m.file.filename} />
        <span class="match-path-stack">
          <span class="browse-file-name">
            <FilenameText name={m.file.filename} />
            {#if m.is_private}
              <span class="badge" title="Private / buddy-only share">
                <Lock size={10} />
              </span>
            {/if}
          </span>
          <button type="button" class="match-folder-link" onclick={() => onOpenSearchFolder(m.dir)}>
            {m.dir}
          </button>
        </span>
      </span>
    {/snippet}

    {#snippet matchQualCell(m: BrowseSearchHitDto)}
      <span class="tabular-nums">{formatAudioQuality(m.file)}</span>
    {/snippet}

    {#snippet matchSizeCell(m: BrowseSearchHitDto)}
      <span class="tabular-nums">{formatBytes(m.file.size)}</span>
    {/snippet}

    {#snippet matchDlCell(m: BrowseSearchHitDto)}
      {@const dlBusy = downloadingKeys?.has(`${m.dir}\0${m.file.filename}`) ?? false}
      <button
        type="button"
        class="btn btn-sm btn-ghost btn-icon row-dl-btn"
        disabled={dlBusy}
        title="Download file"
        aria-label="Download {m.file.filename}"
        onclick={() => onDownloadSearchHit(m)}
      >
        {#if dlBusy}
          <span class="spin" aria-hidden="true"><LoaderCircle size={13} /></span>
        {:else}
          <Download size={13} />
        {/if}
      </button>
    {/snippet}

    {#snippet matchMobileCard(m: BrowseSearchHitDto)}
      <div class="mc-row">
        <div class="mc-main">
          <span class="browse-file-cell">
            <FileTypeIcon ext={m.file.ext} name={m.file.filename} />
            <span class="mc-name"><FilenameText name={m.file.filename} /></span>
          </span>
          <button type="button" class="match-folder-link" onclick={() => onOpenSearchFolder(m.dir)}>
            {m.dir}
          </button>
          <span class="muted tabular-nums">
            {formatAudioQuality(m.file)} · {formatBytes(m.file.size)}
          </span>
        </div>
        {@render matchDlCell(m)}
      </div>
    {/snippet}

    {#if searchError && searchMatches.length === 0}
      <EmptyState
        title="Share search failed"
        hint={searchError instanceof Error ? searchError.message : 'Unable to search cached shares'}
        alert
      >
        {#if onRetrySearch}
          <button type="button" class="btn btn-sm btn-primary" onclick={onRetrySearch}>
            Retry
          </button>
        {/if}
      </EmptyState>
    {:else}
      <DataTable
        rows={searchMatches}
        rowKey={(m) => `${m.dir}\0${m.file.filename}`}
        loading={searchLoading}
        loadingText="Searching cached share list..."
        mobileCard={matchMobileCard}
        columns={[
          { key: 'name', label: 'File / Folder', width: '58%', cell: matchFileCell },
          { key: 'quality', label: 'Quality', width: '20%', cell: matchQualCell },
          { key: 'size', label: 'Size', align: 'right', width: '14%', cell: matchSizeCell },
          { key: 'dl', label: '', align: 'right', width: '44px', cell: matchDlCell },
        ] satisfies Array<TableColumn<BrowseSearchHitDto>>}
        emptyText="No matching files found in cached shares"
      />
    {/if}
  {:else}
    <div class="files-head">
      <span class="files-folder-name" title={currentPath}>{currentFolderName}</span>
      <span class="muted tabular-nums">
        {files.length} file{files.length === 1 ? '' : 's'}
        {#if files.length > 0}
          · {formatBytes(currentFolderBytes)}
        {/if}
      </span>
    </div>

    {#snippet nameCell(f: RemoteFileDto)}
      <span class="browse-file-cell" title={f.filename}>
        <FileTypeIcon ext={f.ext} name={f.filename} />
        <FilenameText name={f.filename} class="browse-file-name" />
      </span>
    {/snippet}

    {#snippet qualCell(f: RemoteFileDto)}
      <span class="tabular-nums">{formatAudioQuality(f)}</span>
    {/snippet}

    {#snippet sizeCell(f: RemoteFileDto)}
      <span class="tabular-nums">{formatBytes(f.size)}</span>
    {/snippet}

    {#snippet lenCell(f: RemoteFileDto)}
      <span class="tabular-nums">{formatDuration(f.duration)}</span>
    {/snippet}

    {#snippet dlCell(f: RemoteFileDto)}
      {@const dlBusy = downloadingKeys?.has(`${currentPath}\0${f.filename}`) ?? false}
      <button
        type="button"
        class="btn btn-sm btn-ghost btn-icon row-dl-btn"
        disabled={dlBusy}
        title="Download file"
        aria-label="Download {f.filename}"
        onclick={() => onDownloadFile(f)}
      >
        {#if dlBusy}
          <span class="spin" aria-hidden="true"><LoaderCircle size={13} /></span>
        {:else}
          <Download size={13} />
        {/if}
      </button>
    {/snippet}

    {#snippet fileMobileCard(f: RemoteFileDto)}
      <div class="mc-row">
        <div class="mc-main">
          <span class="browse-file-cell">
            <FileTypeIcon ext={f.ext} name={f.filename} />
            <span class="mc-name"><FilenameText name={f.filename} /></span>
          </span>
          <span class="muted tabular-nums">
            {formatAudioQuality(f)} · {formatBytes(f.size)} · {formatDuration(f.duration)}
          </span>
        </div>
        {@render dlCell(f)}
      </div>
    {/snippet}

    <DataTable
      rows={files}
      rowKey={(f) => f.filename}
      loading={childrenLoading}
      loadingText="Loading folder contents..."
      mobileCard={fileMobileCard}
      columns={[
        { key: 'name', label: 'File', width: '48%', cell: nameCell },
        { key: 'quality', label: 'Quality', width: '22%', cell: qualCell },
        { key: 'size', label: 'Size', align: 'right', width: '14%', cell: sizeCell },
        { key: 'len', label: 'Length', align: 'right', width: '10%', cell: lenCell },
        { key: 'dl', label: '', align: 'right', width: '44px', cell: dlCell },
      ] satisfies Array<TableColumn<RemoteFileDto>>}
      onRowDoubleClick={onDownloadFile}
      emptyText={hasTreeRows
        ? 'Select a folder in the tree to view its files'
        : 'No files in this directory'}
    />
  {/if}
</div>

<style>
  .files-pane {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
  }

  .files-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    padding: 0.45rem 0.75rem;
    border-bottom: 1px solid var(--color-border);
    background-color: var(--color-surface);
  }

  .files-folder-name {
    font-weight: 600;
    font-size: 12.5px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .browse-file-cell {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    min-width: 0;
    max-width: 100%;
  }

  .browse-file-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .match-path-stack {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .match-folder-link {
    border: none;
    background: transparent;
    padding: 0;
    text-align: left;
    font-size: 11px;
    color: var(--color-text-muted);
    cursor: pointer;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .match-folder-link:hover {
    color: var(--color-accent);
    text-decoration: underline;
  }

  .row-dl-btn {
    color: var(--color-accent);
  }

  .row-dl-btn:hover {
    background-color: var(--color-accent-soft);
    border-color: var(--color-accent-border);
    color: var(--color-accent);
  }

  .mc-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
  }

  .mc-main {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    min-width: 0;
    flex: 1;
  }

  .mc-name {
    font-size: 13px;
    font-weight: 500;
    display: inline-flex;
    min-width: 0;
  }
</style>
