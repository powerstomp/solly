<script lang="ts">
  import { resource } from 'runed';
  import { untrack } from 'svelte';
  import {
    AlertCircle,
    ArrowUp,
    ChevronRight,
    Download,
    FolderDown,
    FolderOpen,
    LoaderCircle,
    MessageSquare,
    RefreshCw,
    RotateCcw,
  } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import { unwrap } from '$lib/api/client';
  import { browseUserChildren, downloadBrowseFolder } from '$lib/api/generated/sdk.gen';
  import type { RemoteFileDto } from '$lib/api/generated/types.gen';
  import {
    ancestorChain,
    breadcrumbsForPath,
    buildVisibleTreeRows,
    folderLeafName,
  } from '$lib/stores/browseTree';
  import { router } from '$lib/stores/router.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { formatAudioQuality, formatBytes, formatDuration } from '$lib/utils/format';

  const INITIAL_TREE_BATCH = 150;
  const TREE_FRAME_BATCH = 600;

  let usernameInput = $state(router.current.params['user'] ?? '');
  let activeUser = $state(router.current.params['user'] ?? '');
  let currentPath = $state(router.current.params['path'] ?? '');
  let folderFilterInput = $state('');
  let folderFilter = $state('');
  let folderFilterTimer: ReturnType<typeof setTimeout> | undefined;
  let renderedLimit = $state(INITIAL_TREE_BATCH);
  let refreshSeq = $state(0);
  let forceNextRefresh = false;
  let downloadingFolder = $state('');

  let childrenByParent = $state<Record<string, string[]>>({});
  let expandedDirs = $state<Record<string, boolean>>({});
  let loadingDirs = $state<Record<string, boolean>>({});

  function resetTreeState(): void {
    clearTimeout(folderFilterTimer);
    childrenByParent = {};
    expandedDirs = {};
    loadingDirs = {};
    folderFilterInput = '';
    folderFilter = '';
    renderedLimit = INITIAL_TREE_BATCH;
  }

  function handleFilterInput(): void {
    clearTimeout(folderFilterTimer);
    if (!folderFilterInput.trim()) {
      folderFilter = '';
      renderedLimit = INITIAL_TREE_BATCH;
      return;
    }
    folderFilterTimer = setTimeout(() => {
      folderFilter = folderFilterInput;
      renderedLimit = INITIAL_TREE_BATCH;
    }, 120);
  }

  $effect(() => {
    return () => clearTimeout(folderFilterTimer);
  });

  $effect(() => {
    const paramUser = router.current.params['user'] ?? '';
    const paramPath = router.current.params['path'] ?? '';
    untrack(() => {
      if (paramUser !== activeUser) {
        usernameInput = paramUser;
        activeUser = paramUser;
        currentPath = paramPath;
        resetTreeState();
      } else if (paramPath !== currentPath) {
        currentPath = paramPath;
      }
    });
  });

  $effect(() => {
    return sse.on('browse.updated', (ev) => {
      // Avoid aborting an in-flight children request that is already waiting for this tree.
      if (ev.username === activeUser && !childrenRes.loading) {
        void childrenRes.refetch();
      }
    });
  });

  async function loadFolderChildren(user: string, path: string): Promise<void> {
    if (!user || loadingDirs[path]) return;
    loadingDirs = { ...loadingDirs, [path]: true };
    try {
      const res = await unwrap(
        browseUserChildren({
          path: { username: user },
          query: path ? { path } : undefined,
        }),
      );
      if (activeUser !== user) return;
      childrenByParent = { ...childrenByParent, [path]: res.subfolders ?? [] };
    } catch {
      // Non-fatal for background ancestor expansion; primary view handles errors.
    } finally {
      if (activeUser === user) {
        const next = { ...loadingDirs };
        delete next[path];
        loadingDirs = next;
      }
    }
  }

  async function syncTreeForPath(user: string, targetPath: string): Promise<void> {
    const ancestors = ancestorChain(targetPath);
    if (ancestors.length > 0) {
      const nextExp = { ...expandedDirs };
      for (const anc of ancestors) {
        if (anc) nextExp[anc] = true;
      }
      expandedDirs = nextExp;
    }
    const parentsToLoad = ancestors.length > 0 ? ancestors : [''];
    const missing = parentsToLoad.filter((p) => !(p in childrenByParent) && !loadingDirs[p]);
    if (missing.length > 0) {
      await Promise.all(missing.map((p) => loadFolderChildren(user, p)));
    }
  }

  const childrenRes = resource(
    () => ({ user: activeUser, path: currentPath, seq: refreshSeq }),
    async (params, _prev, { signal }) => {
      if (!params.user) {
        return null;
      }
      const refresh = forceNextRefresh;
      forceNextRefresh = false;
      const res = await unwrap(
        browseUserChildren({
          path: { username: params.user },
          query: {
            ...(params.path ? { path: params.path } : {}),
            ...(refresh ? { refresh: true } : {}),
          },
          signal,
        }),
      );
      if (activeUser === params.user) {
        childrenByParent = { ...childrenByParent, [params.path]: res.subfolders ?? [] };
        void syncTreeForPath(params.user, params.path);
      }
      return res;
    },
  );

  function openUser(event: SubmitEvent): void {
    event.preventDefault();
    const u = usernameInput.trim();
    if (!u) return;
    activeUser = u;
    currentPath = '';
    resetTreeState();
    router.navigate('browse', { user: u }, true);
  }

  function enterFolder(folderPath: string): void {
    currentPath = folderPath;
    router.navigate(
      'browse',
      folderPath ? { user: activeUser, path: folderPath } : { user: activeUser },
      true,
    );
  }

  async function toggleExpand(folderPath: string): Promise<void> {
    const nextExpanded = !expandedDirs[folderPath];
    expandedDirs = { ...expandedDirs, [folderPath]: nextExpanded };
    if (nextExpanded && !(folderPath in childrenByParent)) {
      await loadFolderChildren(activeUser, folderPath);
    }
  }

  function collapseTree(): void {
    expandedDirs = {};
  }

  function goUp(): void {
    if (!currentPath) return;
    const sep = currentPath.includes('\\') ? '\\' : '/';
    const idx = currentPath.lastIndexOf(sep);
    const parent = idx > 0 ? currentPath.slice(0, idx) : '';
    enterFolder(parent);
  }

  function handleRefresh(): void {
    if (!activeUser || childrenRes.loading) return;
    resetTreeState();
    forceNextRefresh = true;
    refreshSeq += 1;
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
    if (!activeUser || !folderPath || downloadingFolder) return;
    downloadingFolder = folderPath;
    try {
      const res = await unwrap(
        downloadBrowseFolder({
          path: { username: activeUser },
          body: { folder_path: folderPath, recursive: true },
        }),
      );
      await transfersStore.refresh();
      const count = (res.items ?? []).length;
      toasts.success(`Queued ${count} file${count === 1 ? '' : 's'} from folder`);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Folder download failed');
    } finally {
      downloadingFolder = '';
    }
  }

  function handleTreeClick(event: MouseEvent): void {
    const target = event.target;
    if (!(target instanceof Element)) return;
    const btn = target.closest<HTMLElement>('button[data-action]');
    if (!btn) return;
    const row = btn.closest<HTMLElement>('[data-path]');
    const path = row?.dataset.path;
    if (!path) return;
    const action = btn.dataset.action;
    if (action === 'toggle') {
      void toggleExpand(path);
    } else if (action === 'select') {
      enterFolder(path);
    } else if (action === 'download') {
      void downloadFolder(path);
    }
  }

  let files = $derived(childrenRes.current?.files ?? []);
  let rootFolders = $derived(childrenByParent[''] ?? []);
  let treeRows = $derived(
    buildVisibleTreeRows(childrenByParent, expandedDirs, loadingDirs, folderFilter),
  );
  let visibleTreeRows = $derived(
    treeRows.length > renderedLimit ? treeRows.slice(0, renderedLimit) : treeRows,
  );
  let breadcrumbs = $derived(breadcrumbsForPath(currentPath));
  let hasExpanded = $derived(Object.values(expandedDirs).some(Boolean));
  let currentFolderBytes = $derived(files.reduce((sum, f) => sum + f.size, 0));
  let isInitialLoad = $derived(childrenRes.loading && !childrenRes.current);
  let currentFolderName = $derived(folderLeafName(currentPath));

  $effect(() => {
    const total = treeRows.length;
    const limit = renderedLimit;
    if (total <= limit) return;
    const id = requestAnimationFrame(() => {
      renderedLimit = Math.min(total, limit + TREE_FRAME_BATCH);
    });
    return () => cancelAnimationFrame(id);
  });
</script>

<!-- Reusable SVG icon symbols so large directory trees mount zero Svelte icon components per row -->
<svg class="icon-sprite" aria-hidden="true" width="0" height="0">
  <defs>
    <symbol id="browse-chev-right" viewBox="0 0 24 24">
      <path d="m9 18 6-6-6-6" />
    </symbol>
    <symbol id="browse-chev-down" viewBox="0 0 24 24">
      <path d="m6 9 6 6 6-6" />
    </symbol>
    <symbol id="browse-folder" viewBox="0 0 24 24">
      <path
        d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"
      />
    </symbol>
    <symbol id="browse-folder-open" viewBox="0 0 24 24">
      <path
        d="m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2"
      />
    </symbol>
    <symbol id="browse-folder-down" viewBox="0 0 24 24">
      <path
        d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"
      />
      <path d="M12 10v6" />
      <path d="m15 13-3 3-3-3" />
    </symbol>
    <symbol id="browse-loader" viewBox="0 0 24 24">
      <path d="M21 12a9 9 0 1 1-6.219-8.56" />
    </symbol>
  </defs>
</svg>

<section class="browse-page" aria-label="Browse peer shares">
  <form class="toolbar" onsubmit={openUser}>
    <input
      class="field user-input"
      type="text"
      bind:value={usernameInput}
      placeholder="Peer username..."
      aria-label="Peer username"
    />
    <button type="submit" class="btn btn-primary" disabled={!usernameInput.trim()}>
      <FolderOpen size={14} />
      Browse
    </button>

    {#if activeUser}
      <button
        type="button"
        class="btn"
        disabled={childrenRes.loading}
        onclick={handleRefresh}
        title="Fetch a fresh share list from this peer"
      >
        <span class:spin={childrenRes.loading}>
          <RefreshCw size={13} />
        </span>
        {childrenRes.loading ? 'Loading...' : 'Refresh'}
      </button>

      <button
        type="button"
        class="btn"
        title="Open direct message with peer"
        onclick={() => router.navigate('chat', { pm: activeUser })}
      >
        <MessageSquare size={13} />
        Message
      </button>

      <div class="spacer"></div>

      {#if currentPath}
        <button
          type="button"
          class="btn btn-primary"
          disabled={downloadingFolder === currentPath}
          onclick={() => downloadFolder(currentPath)}
        >
          {#if downloadingFolder === currentPath}
            <span class="spin" aria-hidden="true"><LoaderCircle size={13} /></span>
            Queueing...
          {:else}
            <FolderDown size={13} />
            Download Current Folder
          {/if}
        </button>
      {/if}
    {/if}
  </form>

  {#if activeUser}
    <nav class="path-bar" aria-label="Folder breadcrumbs">
      <button
        type="button"
        class="btn btn-sm"
        disabled={!currentPath}
        onclick={goUp}
        title="Parent directory"
      >
        <ArrowUp size={12} />
        Up
      </button>
      <div class="crumbs">
        <button
          type="button"
          class="crumb"
          class:current={!currentPath}
          onclick={() => enterFolder('')}
        >
          {activeUser}
        </button>
        {#each breadcrumbs as crumb, idx (crumb.path)}
          <ChevronRight size={13} class="crumb-sep" />
          <button
            type="button"
            class="crumb"
            class:current={idx === breadcrumbs.length - 1}
            onclick={() => enterFolder(crumb.path)}
            title={crumb.path}
          >
            {crumb.label}
          </button>
        {/each}
      </div>
    </nav>

    {#if childrenRes.loading && !isInitialLoad}
      <div class="loading-bar" aria-hidden="true"></div>
    {/if}

    {#if isInitialLoad}
      <LoadingState
        title="Fetching {activeUser}'s shared folders..."
        hint="Contacting peer over Soulseek. Large libraries may take a few seconds."
      />
    {:else if childrenRes.error}
      <div class="state-center" role="alert">
        <span class="state-icon"><AlertCircle size={26} /></span>
        <h3 class="state-title">Could not load shares for {activeUser}</h3>
        <p class="state-hint">
          {childrenRes.error instanceof Error ? childrenRes.error.message : 'Failed to load shares'}
        </p>
        <div class="retry-row">
          <button type="button" class="btn btn-primary" onclick={() => childrenRes.refetch()}>
            <RotateCcw size={13} />
            Retry
          </button>
          <button type="button" class="btn" onclick={handleRefresh}>
            <RefreshCw size={13} />
            Refresh from peer
          </button>
        </div>
      </div>
    {:else}
      <div class="browse-split">
        <aside class="folders-pane" aria-label="Folder directory tree">
          <div class="pane-head">
            <div class="pane-title-row">
              <span class="pane-title">
                Folders
                {#if treeRows.length > visibleTreeRows.length}
                  <span class="muted tabular-nums">
                    ({visibleTreeRows.length.toLocaleString()}/{treeRows.length.toLocaleString()})
                  </span>
                {/if}
              </span>
              <div class="pane-actions">
                {#if currentPath}
                  <button
                    type="button"
                    class="mini-link"
                    onclick={() => enterFolder('')}
                    title="Jump to root"
                  >
                    Root
                  </button>
                {/if}
                {#if hasExpanded}
                  <button
                    type="button"
                    class="mini-link"
                    onclick={collapseTree}
                    title="Collapse all folders"
                  >
                    Collapse
                  </button>
                {/if}
              </div>
            </div>
            {#if rootFolders.length > 0 || Object.keys(childrenByParent).length > 1}
              <input
                class="field folder-filter"
                type="search"
                bind:value={folderFilterInput}
                oninput={handleFilterInput}
                placeholder="Filter loaded folders..."
                aria-label="Filter loaded folders"
              />
            {/if}
          </div>

          {#if loadingDirs[''] && treeRows.length === 0}
            <p class="muted pad">Loading directory tree...</p>
          {:else if treeRows.length === 0}
            <p class="muted pad">
              {folderFilter.trim() ? 'No matching loaded folders' : 'No shared folders'}
            </p>
          {:else}
            <!-- svelte-ignore a11y_click_events_have_key_events -->
            <ul
              class="folder-list"
              role="tree"
              aria-label="Shared directories"
              onclick={handleTreeClick}
            >
              {#each visibleTreeRows as row (row.path)}
                {@const selected = currentPath === row.path}
                <li
                  class="tree-row"
                  class:selected
                  data-path={row.path}
                  role="treeitem"
                  aria-expanded={row.hasChildren === false ? undefined : row.expanded}
                  aria-selected={selected}
                  style:padding-left="{0.35 + row.depth * 0.9}rem"
                >
                  {#if row.loading}
                    <span class="tree-chevron spin" aria-hidden="true">
                      <svg class="tree-ico" width="12" height="12">
                        <use href="#browse-loader" />
                      </svg>
                    </span>
                  {:else if row.hasChildren === false}
                    <span class="tree-leaf-spacer" aria-hidden="true"></span>
                  {:else}
                    <button
                      type="button"
                      class="tree-chevron"
                      data-action="toggle"
                      aria-label={row.expanded ? `Collapse ${row.name}` : `Expand ${row.name}`}
                    >
                      <svg class="tree-ico" width="13" height="13" aria-hidden="true">
                        <use href={row.expanded ? '#browse-chev-down' : '#browse-chev-right'} />
                      </svg>
                    </button>
                  {/if}

                  <button type="button" class="folder-btn" data-action="select" title={row.path}>
                    <svg class="tree-ico tree-ico-folder" width="14" height="14" aria-hidden="true">
                      <use
                        href={row.expanded || selected ? '#browse-folder-open' : '#browse-folder'}
                      />
                    </svg>
                    <span>{row.name}</span>
                  </button>

                  <button
                    type="button"
                    class="btn btn-sm tree-dl-btn"
                    data-action="download"
                    title="Download folder"
                    disabled={downloadingFolder === row.path}
                  >
                    {#if downloadingFolder === row.path}
                      <span class="spin" aria-hidden="true">
                        <svg class="tree-ico" width="12" height="12">
                          <use href="#browse-loader" />
                        </svg>
                      </span>
                    {:else}
                      <svg class="tree-ico" width="12" height="12" aria-hidden="true">
                        <use href="#browse-folder-down" />
                      </svg>
                    {/if}
                  </button>
                </li>
              {/each}
            </ul>
          {/if}
        </aside>

        <div class="files-pane">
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
            loading={childrenRes.loading}
            loadingText="Loading folder contents..."
            columns={[
              { key: 'name', label: 'File', width: '48%', cell: nameCell },
              { key: 'quality', label: 'Quality', width: '22%', cell: qualCell },
              { key: 'size', label: 'Size', align: 'right', width: '14%', cell: sizeCell },
              { key: 'len', label: 'Length', align: 'right', width: '10%', cell: lenCell },
              { key: 'dl', label: '', align: 'right', width: '50px', cell: dlCell },
            ] satisfies Array<TableColumn<RemoteFileDto>>}
            onRowDoubleClick={downloadFile}
            emptyText={treeRows.length > 0
              ? 'Select a folder in the tree to view its files'
              : 'No files in this directory'}
          />
        </div>
      </div>
    {/if}
  {:else}
    <div class="state-center">
      <span class="state-icon"><FolderOpen size={30} /></span>
      <h3 class="state-title">Browse a Peer's Shared Library</h3>
      <p class="state-hint">
        Enter a Soulseek username above, or click Browse from any search result, transfer, or buddy.
      </p>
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

  .spacer {
    flex: 1;
  }

  .path-bar {
    display: flex;
    align-items: center;
    gap: 0.55rem;
    padding: 0.45rem 0.875rem;
    border-bottom: 1px solid var(--color-border);
    background-color: var(--color-bg);
    font-size: 12.5px;
    min-width: 0;
  }

  .crumbs {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.2rem;
    min-width: 0;
  }

  .crumb {
    border: none;
    background: transparent;
    padding: 0.15rem 0.35rem;
    border-radius: 4px;
    color: var(--color-accent);
    font-size: 12.5px;
    max-width: 24rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .crumb:hover {
    background-color: var(--color-surface-elevated);
  }

  .crumb.current {
    color: var(--color-text);
    font-weight: 600;
  }

  :global(.crumb-sep) {
    color: var(--color-text-dim);
    flex-shrink: 0;
  }

  .retry-row {
    display: flex;
    gap: 0.5rem;
    margin-top: 0.25rem;
  }

  .browse-split {
    display: grid;
    grid-template-columns: 20rem 1fr;
    flex: 1;
    min-height: 0;
  }

  .folders-pane {
    display: flex;
    flex-direction: column;
    border-right: 1px solid var(--color-border);
    background-color: var(--color-surface);
    min-height: 0;
  }

  .pane-head {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
    padding: 0.5rem 0.75rem;
    border-bottom: 1px solid var(--color-border);
  }

  .pane-title-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }

  .pane-title {
    font-size: 12px;
    font-weight: 600;
    color: var(--color-text-muted);
  }

  .pane-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
  }

  .mini-link {
    border: none;
    background: transparent;
    padding: 0;
    font-size: 11.5px;
    color: var(--color-accent);
  }

  .mini-link:hover {
    text-decoration: underline;
  }

  .folder-filter {
    padding: 0.25rem 0.5rem;
    font-size: 12px;
  }

  .folder-list {
    list-style: none;
    margin: 0;
    padding: 0.3rem;
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
    overflow-y: auto;
    flex: 1;
  }

  .icon-sprite {
    position: absolute;
    width: 0;
    height: 0;
    overflow: hidden;
    pointer-events: none;
  }

  .tree-ico {
    fill: none;
    stroke: currentColor;
    stroke-width: 2;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex-shrink: 0;
  }

  .tree-row {
    display: flex;
    align-items: center;
    gap: 0.15rem;
    height: 26px;
    border-radius: 5px;
    padding-right: 0.2rem;
    min-width: 0;
    content-visibility: auto;
    contain-intrinsic-size: auto 26px;
    contain: layout style;
  }

  .tree-row:hover {
    background-color: var(--color-surface-hover);
  }

  .tree-row.selected {
    background-color: var(--color-accent-soft);
  }

  .tree-row.selected .folder-btn {
    color: var(--color-text);
    font-weight: 600;
  }

  .tree-chevron {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 1.25rem;
    height: 1.25rem;
    flex-shrink: 0;
    border: none;
    border-radius: 4px;
    background: transparent;
    padding: 0;
    color: var(--color-text-muted);
  }

  .tree-chevron:hover {
    color: var(--color-text);
    background-color: var(--color-surface-elevated);
  }

  .tree-leaf-spacer {
    width: 1.25rem;
    flex-shrink: 0;
  }

  .folder-btn {
    flex: 1;
    display: flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.3rem 0.3rem;
    border: none;
    background: transparent;
    text-align: left;
    min-width: 0;
    font-size: 12.5px;
  }

  .folder-btn span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .tree-dl-btn {
    opacity: 0.55;
    flex-shrink: 0;
  }

  .tree-row:hover .tree-dl-btn,
  .tree-dl-btn:focus-visible {
    opacity: 1;
  }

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

  .pad {
    padding: 0.75rem;
  }

  .muted {
    color: var(--color-text-muted);
    font-size: 12px;
  }

  @media (max-width: 760px) {
    .browse-split {
      grid-template-columns: 1fr;
      grid-template-rows: 13rem 1fr;
    }

    .folders-pane {
      border-right: none;
      border-bottom: 1px solid var(--color-border);
    }
  }
</style>
