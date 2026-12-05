<script lang="ts">
  import { resource } from 'runed';
  import { ChevronRight, Download, Folder, FolderDown, RefreshCw } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import { unwrap } from '$lib/api/client';
  import {
    browseUserChildren,
    downloadBrowseFolder,
    refreshBrowseUser,
  } from '$lib/api/generated/sdk.gen';
  import type { RemoteFileDto } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { formatAudioQuality, formatBytes, formatDuration } from '$lib/utils/format';

  let usernameInput = $state(router.current.params['user'] ?? '');
  let activeUser = $state(router.current.params['user'] ?? '');
  let currentPath = $state(router.current.params['path'] ?? '');
  let refreshing = $state(false);

  $effect(() => {
    const paramUser = router.current.params['user'] ?? '';
    const paramPath = router.current.params['path'] ?? '';
    if (paramUser && paramUser !== activeUser) {
      usernameInput = paramUser;
      activeUser = paramUser;
      currentPath = paramPath;
    }
  });

  $effect(() => {
    return sse.on('browse.updated', (ev) => {
      if (ev.username === activeUser) {
        void childrenRes.refetch();
      }
    });
  });

  const childrenRes = resource(
    () => ({ user: activeUser, path: currentPath }),
    async (params, _prev, { signal }) => {
      if (!params.user) {
        return null;
      }
      return unwrap(
        browseUserChildren({
          path: { username: params.user },
          query: params.path ? { path: params.path } : undefined,
          signal,
        }),
      );
    },
  );

  function openUser(event: SubmitEvent): void {
    event.preventDefault();
    const u = usernameInput.trim();
    if (!u) return;
    activeUser = u;
    currentPath = '';
    router.navigate('browse', { user: u }, true);
  }

  function enterFolder(folderPath: string): void {
    currentPath = folderPath;
    router.navigate('browse', { user: activeUser, path: folderPath }, true);
  }

  function goUp(): void {
    if (!currentPath) return;
    const sep = currentPath.includes('\\') ? '\\' : '/';
    const idx = currentPath.lastIndexOf(sep);
    const parent = idx > 0 ? currentPath.slice(0, idx) : '';
    currentPath = parent;
    router.navigate(
      'browse',
      parent ? { user: activeUser, path: parent } : { user: activeUser },
      true,
    );
  }

  async function handleRefresh(): Promise<void> {
    if (!activeUser) return;
    refreshing = true;
    try {
      await unwrap(refreshBrowseUser({ path: { username: activeUser } }));
      await childrenRes.refetch();
      toasts.success(`Refreshed shares for ${activeUser}`);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Refresh failed');
    } finally {
      refreshing = false;
    }
  }

  function joinVirtPath(dir: string, filename: string): string {
    if (!dir) return filename;
    const sep = dir.includes('\\') ? '\\' : '/';
    return dir.endsWith(sep) ? `${dir}${filename}` : `${dir}${sep}${filename}`;
  }

  async function downloadFile(file: RemoteFileDto): Promise<void> {
    if (!activeUser) return;
    await transfersStore.enqueue({
      username: activeUser,
      virt_path: joinVirtPath(currentPath, file.name),
      size: file.size,
    });
  }

  async function downloadFolder(folderPath: string): Promise<void> {
    if (!activeUser || !folderPath) return;
    try {
      const res = await unwrap(
        downloadBrowseFolder({
          path: { username: activeUser },
          body: { folder_path: folderPath, recursive: true },
        }),
      );
      await transfersStore.refresh();
      toasts.success(`Queued ${(res.items ?? []).length} files from folder`);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Folder download failed');
    }
  }

  let subfolders = $derived(childrenRes.current?.subfolders ?? []);
  let files = $derived(childrenRes.current?.files ?? []);
</script>

<section class="browse-page" aria-label="Browse peer shares">
  <form class="toolbar" onsubmit={openUser}>
    <input
      class="field user-input"
      type="text"
      bind:value={usernameInput}
      placeholder="Peer username..."
      aria-label="Peer username"
    />
    <button type="submit" class="btn btn-primary" disabled={!usernameInput.trim()}> Browse </button>
    {#if activeUser}
      <button type="button" class="btn" disabled={refreshing} onclick={handleRefresh}>
        <RefreshCw size={13} />
        {refreshing ? 'Refreshing...' : 'Refresh'}
      </button>
      {#if currentPath}
        <button type="button" class="btn" onclick={() => downloadFolder(currentPath)}>
          <FolderDown size={13} />
          Download Current Folder
        </button>
      {/if}
    {/if}
  </form>

  {#if activeUser}
    <div class="path-bar">
      <button type="button" class="btn btn-sm" disabled={!currentPath} onclick={goUp}> Up </button>
      <span class="path-text">{activeUser}</span>
      {#if currentPath}
        <ChevronRight size={13} />
        <span class="path-current">{currentPath}</span>
      {:else}
        <span class="muted">(root)</span>
      {/if}
    </div>

    {#if childrenRes.error}
      <div class="error-box" role="alert">
        {childrenRes.error instanceof Error ? childrenRes.error.message : 'Failed to load shares'}
      </div>
    {:else}
      <div class="browse-split">
        <aside class="folders-pane" aria-label="Subfolders">
          <div class="pane-title">Folders ({subfolders.length})</div>
          {#if subfolders.length === 0}
            <p class="muted pad">No subfolders</p>
          {:else}
            <ul class="folder-list">
              {#each subfolders as folder (folder)}
                <li class="folder-item">
                  <button
                    type="button"
                    class="folder-btn"
                    onclick={() => enterFolder(folder)}
                    title={folder}
                  >
                    <Folder size={14} />
                    <span>{folder.split(/[\\/]/).filter(Boolean).pop() ?? folder}</span>
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm"
                    title="Download folder"
                    onclick={() => downloadFolder(folder)}
                  >
                    <FolderDown size={12} />
                  </button>
                </li>
              {/each}
            </ul>
          {/if}
        </aside>

        <div class="files-pane">
          {#snippet nameCell(f: RemoteFileDto)}
            <span title={f.name}>{f.name}</span>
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
            <button
              type="button"
              class="btn btn-sm btn-primary"
              title="Download file"
              onclick={() => downloadFile(f)}
            >
              <Download size={12} />
            </button>
          {/snippet}

          <DataTable
            rows={files}
            rowKey={(f) => f.name}
            columns={[
              { key: 'name', label: 'File', width: '48%', cell: nameCell },
              { key: 'quality', label: 'Quality', width: '22%', cell: qualCell },
              { key: 'size', label: 'Size', align: 'right', width: '14%', cell: sizeCell },
              { key: 'len', label: 'Length', align: 'right', width: '10%', cell: lenCell },
              { key: 'dl', label: '', align: 'right', width: '50px', cell: dlCell },
            ] satisfies Array<TableColumn<RemoteFileDto>>}
            onRowDoubleClick={downloadFile}
            emptyText={childrenRes.loading
              ? 'Fetching share tree...'
              : 'No files in this directory'}
          />
        </div>
      </div>
    {/if}
  {:else}
    <div class="empty-state">
      <p>Enter a Soulseek username to browse their shared folders.</p>
    </div>
  {/if}
</section>

<style>
  .browse-page {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
  }

  .user-input {
    width: 16rem;
  }

  .path-bar {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    padding: 0.45rem 0.875rem;
    border-bottom: 1px solid var(--color-border);
    background-color: var(--color-bg);
    font-size: 12.5px;
  }

  .path-text {
    font-weight: 600;
  }

  .path-current {
    font-family: var(--font-mono);
    font-size: 12px;
    color: var(--color-text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .browse-split {
    display: grid;
    grid-template-columns: 17rem 1fr;
    flex: 1;
    min-height: 0;
  }

  .folders-pane {
    border-right: 1px solid var(--color-border);
    background-color: var(--color-surface);
    overflow-y: auto;
  }

  .pane-title {
    padding: 0.5rem 0.75rem;
    font-size: 12px;
    font-weight: 600;
    color: var(--color-text-muted);
    border-bottom: 1px solid var(--color-border);
  }

  .folder-list {
    list-style: none;
    margin: 0;
    padding: 0.25rem;
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
  }

  .folder-item {
    display: flex;
    align-items: center;
    gap: 0.25rem;
  }

  .folder-btn {
    flex: 1;
    display: flex;
    align-items: center;
    gap: 0.45rem;
    padding: 0.35rem 0.5rem;
    border: none;
    border-radius: 5px;
    background: transparent;
    text-align: left;
    min-width: 0;
  }

  .folder-btn:hover {
    background-color: var(--color-surface-hover);
  }

  .folder-btn span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .files-pane {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
  }

  .pad {
    padding: 0.75rem;
  }

  .muted {
    color: var(--color-text-dim);
    font-size: 12px;
  }

  .error-box,
  .empty-state {
    flex: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 1.5rem;
    color: var(--color-text-muted);
  }

  .error-box {
    color: var(--color-danger);
  }

  @media (max-width: 760px) {
    .browse-split {
      grid-template-columns: 1fr;
      grid-template-rows: 12rem 1fr;
    }

    .folders-pane {
      border-right: none;
      border-bottom: 1px solid var(--color-border);
    }
  }
</style>
