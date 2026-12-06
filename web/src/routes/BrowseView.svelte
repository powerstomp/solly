<script lang="ts">
  import { onMount } from 'svelte';
  import { Debounced, PersistedState, resource, watch } from 'runed';
  import { SvelteMap, SvelteSet } from 'svelte/reactivity';
  import {
    AlertCircle,
    ArrowUp,
    ChevronRight,
    Download,
    FolderDown,
    FolderOpen,
    Info,
    LoaderCircle,
    MessageSquare,
    RefreshCw,
    RotateCcw,
    Search,
    X,
  } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import { unwrap } from '$lib/api/client';
  import {
    browseUserChildren,
    closeBrowseUser,
    downloadBrowseFolder,
    listCachedBrowses,
    searchBrowseUser,
  } from '$lib/api/generated/sdk.gen';
  import type { BrowseSearchHitDto, RemoteFileDto } from '$lib/api/generated/types.gen';
  import {
    ancestorChain,
    breadcrumbsForPath,
    buildVisibleTreeRows,
    DEFAULT_FOLDER_CHILD_LIMIT,
    FOLDER_CHILD_STEP,
    folderLeafName,
    limitIncludingChild,
    treeRowKey,
  } from '$lib/stores/browseTree';
  import { router } from '$lib/stores/router.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';
  import { formatAudioQuality, formatBytes, formatDuration } from '$lib/utils/format';

  let usernameInput = $state(router.current.params['user'] ?? '');
  let activeUser = $state(router.current.params['user'] ?? '');
  let currentPath = $state(router.current.params['path'] ?? '');
  let folderFilterInput = $state('');
  const debouncedFilter = new Debounced(() => folderFilterInput, 120);
  let folderFilter = $derived(folderFilterInput.trim() ? debouncedFilter.current : '');
  let treeSearchInput = $state('');
  const debouncedTreeSearch = new Debounced(() => treeSearchInput.trim(), 200);
  let treeSearchQuery = $derived(treeSearchInput.trim() ? debouncedTreeSearch.current : '');

  const rememberedPaths = new Map<string, string>();

  let refreshSeq = $state(0);
  let forceNextRefresh = false;
  let downloadingFolder = $state('');

  const treeWidth = new PersistedState<number>('sovlseek.browse_tree_width', 360);
  let resizingTree = $state(false);
  let resizeStartX = 0;
  let resizeStartWidth = 360;

  function clampTreeWidth(px: number): number {
    return Math.max(220, Math.min(640, Math.round(px)));
  }

  function startTreeResize(event: PointerEvent): void {
    const target = event.currentTarget;
    if (!(target instanceof HTMLElement)) return;
    target.setPointerCapture(event.pointerId);
    resizingTree = true;
    resizeStartX = event.clientX;
    resizeStartWidth = clampTreeWidth(treeWidth.current);
  }

  function moveTreeResize(event: PointerEvent): void {
    if (!resizingTree) return;
    treeWidth.current = clampTreeWidth(resizeStartWidth + (event.clientX - resizeStartX));
  }

  function stopTreeResize(event: PointerEvent): void {
    if (!resizingTree) return;
    resizingTree = false;
    const target = event.currentTarget;
    if (target instanceof HTMLElement && target.hasPointerCapture(event.pointerId)) {
      target.releasePointerCapture(event.pointerId);
    }
  }

  function keyTreeResize(event: KeyboardEvent): void {
    if (event.key === 'ArrowLeft') {
      event.preventDefault();
      treeWidth.current = clampTreeWidth(treeWidth.current - 24);
    } else if (event.key === 'ArrowRight') {
      event.preventDefault();
      treeWidth.current = clampTreeWidth(treeWidth.current + 24);
    }
  }

  const childrenByParent = new SvelteMap<string, string[]>();
  const expandedDirs = new SvelteSet<string>();
  const loadingDirs = new SvelteSet<string>();
  const childLimits = new SvelteMap<string, number>();

  function resetTreeState(): void {
    childrenByParent.clear();
    expandedDirs.clear();
    loadingDirs.clear();
    childLimits.clear();
    folderFilterInput = '';
    debouncedFilter.setImmediately('');
    treeSearchInput = '';
    debouncedTreeSearch.setImmediately('');
  }

  onMount(() => {
    if (router.current.params['user']) {
      rememberedPaths.set(router.current.params['user'], router.current.params['path'] ?? '');
      return;
    }
    void (async () => {
      try {
        const res = await unwrap(listCachedBrowses());
        const cached = res.items?.[0];
        if (!cached || activeUser) return;
        const savedPath = rememberedPaths.get(cached.username) ?? '';
        usernameInput = cached.username;
        activeUser = cached.username;
        currentPath = savedPath;
        router.navigate(
          'browse',
          savedPath ? { user: cached.username, path: savedPath } : { user: cached.username },
          true,
        );
      } catch {
        // Ignore background restore errors when offline or unauthenticated.
      }
    })();
  });

  watch(
    () => [router.current.params['user'] ?? '', router.current.params['path'] ?? ''] as const,
    ([paramUser, paramPath]) => {
      if (paramUser !== activeUser) {
        usernameInput = paramUser;
        activeUser = paramUser;
        currentPath = paramPath;
        resetTreeState();
      } else if (paramPath !== currentPath) {
        currentPath = paramPath;
      }
    },
    { lazy: true },
  );

  $effect(() => {
    return sse.on('browse.updated', (ev) => {
      // Avoid aborting an in-flight children request that is already waiting for this tree.
      if (ev.username === activeUser && !childrenRes.loading) {
        void childrenRes.refetch();
      }
    });
  });

  async function loadFolderChildren(user: string, path: string): Promise<void> {
    if (!user || loadingDirs.has(path)) return;
    loadingDirs.add(path);
    try {
      const res = await unwrap(
        browseUserChildren({
          path: { username: user },
          query: path ? { path } : undefined,
        }),
      );
      if (activeUser !== user) return;
      childrenByParent.set(path, res.subfolders ?? []);
    } catch {
      // Non-fatal for background ancestor expansion; primary view handles errors.
    } finally {
      if (activeUser === user) {
        loadingDirs.delete(path);
      }
    }
  }

  function revealTargetChildren(targetPath: string): void {
    const crumbs = breadcrumbsForPath(targetPath);
    const ancestors = ancestorChain(targetPath);
    for (let i = 0; i < ancestors.length && i < crumbs.length; i++) {
      const parent = ancestors[i]!;
      const child = crumbs[i]!.path;
      const kids = childrenByParent.get(parent);
      if (!kids) continue;
      const curLimit = childLimits.get(parent) ?? DEFAULT_FOLDER_CHILD_LIMIT;
      const needed = limitIncludingChild(kids, child, curLimit, FOLDER_CHILD_STEP);
      if (needed > curLimit) {
        childLimits.set(parent, needed);
      }
    }
  }

  async function syncTreeForPath(user: string, targetPath: string): Promise<void> {
    const ancestors = ancestorChain(targetPath);
    for (const anc of ancestors) {
      if (anc) expandedDirs.add(anc);
    }
    const parentsToLoad = ancestors.length > 0 ? ancestors : [''];
    const missing = parentsToLoad.filter((p) => !childrenByParent.has(p) && !loadingDirs.has(p));
    if (missing.length > 0) {
      await Promise.all(missing.map((p) => loadFolderChildren(user, p)));
    }
    if (activeUser === user && targetPath) {
      revealTargetChildren(targetPath);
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
        childrenByParent.set(params.path, res.subfolders ?? []);
        void syncTreeForPath(params.user, params.path);
      }
      return res;
    },
  );

  const searchTreeRes = resource(
    () => ({ user: activeUser, q: treeSearchQuery }),
    async (params, _prev, { signal }) => {
      if (!params.user || !params.q) {
        return null;
      }
      return unwrap(
        searchBrowseUser({
          path: { username: params.user },
          query: { q: params.q, limit: 150 },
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
    rememberedPaths.set(u, '');
    resetTreeState();
    router.navigate('browse', { user: u }, true);
  }

  function enterFolder(folderPath: string): void {
    currentPath = folderPath;
    if (activeUser) {
      rememberedPaths.set(activeUser, folderPath);
    }
    router.navigate(
      'browse',
      folderPath ? { user: activeUser, path: folderPath } : { user: activeUser },
      true,
    );
  }

  async function closeActiveBrowse(): Promise<void> {
    if (!activeUser) return;
    const target = activeUser;
    try {
      await unwrap(closeBrowseUser({ path: { username: target } }));
    } catch {
      // Clear client state even if cache already expired.
    }
    rememberedPaths.delete(target);
    activeUser = '';
    currentPath = '';
    usernameInput = '';
    resetTreeState();
    router.navigate('browse', undefined, true);
    toasts.success(`Closed browse session for ${target}`);
  }

  async function toggleExpand(folderPath: string): Promise<void> {
    if (expandedDirs.has(folderPath)) {
      expandedDirs.delete(folderPath);
      return;
    }
    expandedDirs.add(folderPath);
    if (!childrenByParent.has(folderPath)) {
      await loadFolderChildren(activeUser, folderPath);
    }
  }

  function showMoreChildren(parentPath: string, increment: number): void {
    const current = childLimits.get(parentPath) ?? DEFAULT_FOLDER_CHILD_LIMIT;
    childLimits.set(parentPath, current + increment);
  }

  function showAllChildren(parentPath: string, total: number): void {
    childLimits.set(parentPath, total);
  }

  function collapseTree(): void {
    expandedDirs.clear();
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
    const action = btn.dataset.action;
    if (action === 'more') {
      const parent = btn.dataset.parent ?? '';
      showMoreChildren(parent, FOLDER_CHILD_STEP);
      return;
    }
    if (action === 'more-all') {
      const parent = btn.dataset.parent ?? '';
      const total = Number(btn.dataset.total ?? '0');
      if (total > 0) showAllChildren(parent, total);
      return;
    }
    const row = btn.closest<HTMLElement>('[data-path]');
    const path = row?.dataset.path;
    if (!path) return;
    if (action === 'toggle') {
      void toggleExpand(path);
    } else if (action === 'select') {
      enterFolder(path);
    } else if (action === 'download') {
      void downloadFolder(path);
    }
  }

  let files = $derived(childrenRes.current?.files ?? []);
  let rootFolders = $derived(childrenByParent.get('') ?? []);
  let treeRows = $derived(
    buildVisibleTreeRows(childrenByParent, expandedDirs, loadingDirs, folderFilter, childLimits),
  );
  let breadcrumbs = $derived(breadcrumbsForPath(currentPath));
  let hasExpanded = $derived(expandedDirs.size > 0);
  let currentFolderBytes = $derived(files.reduce((sum, f) => sum + f.size, 0));
  let isInitialLoad = $derived(childrenRes.loading && !childrenRes.current);
  let currentFolderName = $derived(folderLeafName(currentPath));
</script>

<PageFrame label="Browse peer shares" onSubmit={openUser}>
  {#snippet toolbar()}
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
        title="View peer info & relationship"
        onclick={() => void userInfoModal.open(activeUser, currentPath)}
      >
        <Info size={13} />
        User Info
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

      <button
        type="button"
        class="btn btn-ghost"
        title="Unload browse cache and close session"
        onclick={() => void closeActiveBrowse()}
      >
        <X size={13} />
        Close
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
  {/snippet}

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
      <div class="share-search-box">
        <Search size={13} class="share-search-ico" />
        <input
          class="field field-sm share-search-input"
          type="search"
          bind:value={treeSearchInput}
          placeholder="Search all shared files..."
          aria-label="Search inside peer shares"
        />
      </div>
    </nav>

    <div class="browse-stage">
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
            {childrenRes.error instanceof Error
              ? childrenRes.error.message
              : 'Failed to load shares'}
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
        <div class="browse-split" style:--tree-width="{clampTreeWidth(treeWidth.current)}px">
          <aside class="folders-pane" aria-label="Folder directory tree">
            <div class="pane-head">
              <div class="pane-title-row">
                <span class="pane-title">Folders</span>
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
              {#if rootFolders.length > 0 || childrenByParent.size > 1}
                <input
                  class="field field-sm"
                  type="search"
                  bind:value={folderFilterInput}
                  placeholder="Filter loaded folders..."
                  aria-label="Filter loaded folders"
                />
              {/if}
            </div>

            {#if loadingDirs.has('') && treeRows.length === 0}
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
                {#each treeRows as row (treeRowKey(row))}
                  {#if row.kind === 'more'}
                    <li
                      class="tree-row tree-more-row"
                      style:padding-left="{0.5 + row.depth * 0.9}rem"
                    >
                      <button
                        type="button"
                        class="more-btn"
                        data-action="more"
                        data-parent={row.parentPath}
                      >
                        +{Math.min(FOLDER_CHILD_STEP, row.remaining).toLocaleString()} more ({row.remaining.toLocaleString()}
                        left)
                      </button>
                      {#if row.remaining > FOLDER_CHILD_STEP}
                        <button
                          type="button"
                          class="mini-link"
                          data-action="more-all"
                          data-parent={row.parentPath}
                          data-total={row.total}
                        >
                          Show all
                        </button>
                      {/if}
                    </li>
                  {:else}
                    {@const selected = currentPath === row.path}
                    <li
                      class="tree-row"
                      class:selected
                      class:leaf={row.hasChildren === false}
                      data-path={row.path}
                      role="treeitem"
                      aria-expanded={row.hasChildren === false ? undefined : row.expanded}
                      aria-selected={selected}
                      style:padding-left="{0.35 +
                        row.depth * 0.9 +
                        (row.hasChildren === false ? 1.25 : 0)}rem"
                    >
                      {#if row.loading}
                        <span class="tree-chevron ico ico-loader spin" aria-hidden="true"></span>
                      {:else if row.hasChildren !== false}
                        <button
                          type="button"
                          class="tree-chevron ico ico-chev"
                          class:expanded={row.expanded}
                          data-action="toggle"
                          aria-label={row.expanded ? `Collapse ${row.name}` : `Expand ${row.name}`}
                        ></button>
                      {/if}

                      <button
                        type="button"
                        class="folder-btn"
                        class:open={row.expanded || selected}
                        data-action="select"
                        title={row.path}
                      >
                        {row.name}
                      </button>

                      <button
                        type="button"
                        class="tree-dl-btn ico ico-dl"
                        class:busy={downloadingFolder === row.path}
                        class:spin={downloadingFolder === row.path}
                        data-action="download"
                        title="Download folder"
                        aria-label="Download {row.name}"
                        disabled={downloadingFolder === row.path}
                      ></button>
                    </li>
                  {/if}
                {/each}
              </ul>
            {/if}
          </aside>

          <button
            type="button"
            class="split-resizer"
            class:dragging={resizingTree}
            aria-label="Resize folder pane"
            onpointerdown={startTreeResize}
            onpointermove={moveTreeResize}
            onpointerup={stopTreeResize}
            onpointercancel={stopTreeResize}
            onkeydown={keyTreeResize}
          ></button>

          <div class="files-pane">
            {#if treeSearchQuery}
              {@const searchMatches = searchTreeRes.current?.matches ?? []}
              <div class="files-head">
                <span class="files-folder-name">Search: "{treeSearchQuery}"</span>
                <span class="muted tabular-nums">
                  {searchMatches.length} match{searchMatches.length === 1 ? '' : 'es'}
                </span>
              </div>

              {#snippet matchFileCell(m: BrowseSearchHitDto)}
                <span class="browse-file-cell" title="{m.folder_path}\{m.file.name}">
                  <FileTypeIcon ext={m.file.ext} name={m.file.name} />
                  <span class="match-path-stack">
                    <span class="browse-file-name">{m.file.name}</span>
                    <button
                      type="button"
                      class="match-folder-link"
                      onclick={() => {
                        treeSearchInput = '';
                        enterFolder(m.folder_path);
                      }}
                    >
                      {m.folder_path}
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
                <button
                  type="button"
                  class="btn btn-sm btn-ghost btn-icon row-dl-btn"
                  title="Download file"
                  aria-label="Download {m.file.name}"
                  onclick={() =>
                    void transfersStore.enqueue({
                      username: activeUser,
                      virt_path: joinVirtPath(m.folder_path, m.file.name),
                      size: m.file.size,
                    })}
                >
                  <Download size={13} />
                </button>
              {/snippet}

              <DataTable
                rows={searchMatches}
                rowKey={(m) => `${m.folder_path}\0${m.file.name}`}
                loading={searchTreeRes.loading}
                loadingText="Searching cached share list..."
                columns={[
                  { key: 'name', label: 'File / Folder', width: '58%', cell: matchFileCell },
                  { key: 'quality', label: 'Quality', width: '20%', cell: matchQualCell },
                  { key: 'size', label: 'Size', align: 'right', width: '14%', cell: matchSizeCell },
                  { key: 'dl', label: '', align: 'right', width: '44px', cell: matchDlCell },
                ] satisfies Array<TableColumn<BrowseSearchHitDto>>}
                emptyText="No matching files found in cached shares"
              />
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
                <span class="browse-file-cell" title={f.name}>
                  <FileTypeIcon ext={f.ext} name={f.name} />
                  <span class="browse-file-name">{f.name}</span>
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
                <button
                  type="button"
                  class="btn btn-sm btn-ghost btn-icon row-dl-btn"
                  title="Download file"
                  aria-label="Download {f.name}"
                  onclick={() => downloadFile(f)}
                >
                  <Download size={13} />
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
                  { key: 'dl', label: '', align: 'right', width: '44px', cell: dlCell },
                ] satisfies Array<TableColumn<RemoteFileDto>>}
                onRowDoubleClick={downloadFile}
                emptyText={treeRows.length > 0
                  ? 'Select a folder in the tree to view its files'
                  : 'No files in this directory'}
              />
            {/if}
          </div>
        </div>
      {/if}
    </div>
  {:else}
    <div class="state-center">
      <span class="state-icon"><FolderOpen size={30} /></span>
      <h3 class="state-title">Browse a Peer's Shared Library</h3>
      <p class="state-hint">
        Enter a Soulseek username above, or click Browse from any search result, transfer, or buddy.
      </p>
    </div>
  {/if}
</PageFrame>

<style>
  .user-input {
    width: 16rem;
  }

  .path-bar {
    display: flex;
    align-items: center;
    gap: 0.55rem;
    padding: 0.4rem 0.875rem;
    border-bottom: 1px solid var(--color-border);
    background-color: var(--color-bg);
    font-size: 12.5px;
    min-width: 0;
  }

  .crumbs {
    display: flex;
    align-items: center;
    flex-wrap: nowrap;
    overflow-x: auto;
    gap: 0.2rem;
    flex: 1;
    min-width: 0;
  }

  .share-search-box {
    position: relative;
    display: flex;
    align-items: center;
    flex-shrink: 0;
    width: 15rem;
  }

  :global(.share-search-ico) {
    position: absolute;
    left: 0.5rem;
    color: var(--color-text-dim);
    pointer-events: none;
  }

  .share-search-input {
    padding-left: 1.65rem;
    width: 100%;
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

  .crumb {
    border: none;
    background: transparent;
    padding: 0.15rem 0.35rem;
    border-radius: 4px;
    color: var(--color-accent);
    font-size: 12.5px;
    max-width: 22rem;
    flex-shrink: 0;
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

  .browse-stage {
    position: relative;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  .browse-split {
    display: grid;
    grid-template-columns: var(--tree-width, 360px) 5px 1fr;
    flex: 1;
    min-height: 0;
  }

  .folders-pane {
    display: flex;
    flex-direction: column;
    background-color: var(--color-surface);
    min-width: 0;
    min-height: 0;
  }

  .split-resizer {
    border: none;
    padding: 0;
    margin: 0;
    width: 5px;
    cursor: col-resize;
    background-color: var(--color-border);
    transition: background-color 120ms ease;
  }

  .split-resizer:hover,
  .split-resizer.dragging,
  .split-resizer:focus-visible {
    background-color: var(--color-accent);
    outline: none;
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
    flex-shrink: 0;
  }

  .mini-link:hover {
    text-decoration: underline;
  }

  .folder-list {
    display: block;
    list-style: none;
    margin: 0;
    padding: 0.3rem;
    overflow-y: auto;
    flex: 1;
  }

  .tree-row {
    display: flex;
    align-items: center;
    gap: 0.15rem;
    height: 26px;
    margin-bottom: 1px;
    border-radius: 5px;
    padding-right: 0.2rem;
    min-width: 0;
    contain: strict;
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

  .tree-more-row {
    justify-content: space-between;
    padding-right: 0.4rem;
  }

  .tree-more-row:hover {
    background-color: transparent;
  }

  .more-btn {
    border: none;
    background: transparent;
    padding: 0.15rem 0.3rem;
    font-size: 12px;
    color: var(--color-accent);
    text-align: left;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .more-btn:hover {
    text-decoration: underline;
  }

  /* CSS mask icons render zero <svg> or <use> DOM nodes per tree row */
  .ico::before,
  .folder-btn::before {
    content: '';
    display: block;
    width: 13px;
    height: 13px;
    background-color: currentColor;
    -webkit-mask-repeat: no-repeat;
    mask-repeat: no-repeat;
    -webkit-mask-position: center;
    mask-position: center;
    -webkit-mask-size: contain;
    mask-size: contain;
  }

  .ico-chev::before {
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='m9 18 6-6-6-6'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='m9 18 6-6-6-6'/%3E%3C/svg%3E");
  }

  .ico-chev.expanded::before {
    transform: rotate(90deg);
  }

  .ico-loader::before {
    width: 12px;
    height: 12px;
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M21 12a9 9 0 1 1-6.219-8.56'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M21 12a9 9 0 1 1-6.219-8.56'/%3E%3C/svg%3E");
  }

  .ico-dl::before {
    width: 12px;
    height: 12px;
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z'/%3E%3Cpath d='M12 10v6'/%3E%3Cpath d='m15 13-3 3-3-3'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z'/%3E%3Cpath d='M12 10v6'/%3E%3Cpath d='m15 13-3 3-3-3'/%3E%3C/svg%3E");
  }

  .ico-dl.busy::before {
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M21 12a9 9 0 1 1-6.219-8.56'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M21 12a9 9 0 1 1-6.219-8.56'/%3E%3C/svg%3E");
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

  .folder-btn {
    position: relative;
    flex: 1;
    display: block;
    padding: 0 0.3rem 0 1.45rem;
    height: 24px;
    line-height: 24px;
    border: none;
    background: transparent;
    text-align: left;
    min-width: 0;
    font-size: 12.5px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .folder-btn::before {
    position: absolute;
    left: 0.25rem;
    top: 50%;
    transform: translateY(-50%);
    width: 14px;
    height: 14px;
    color: var(--color-accent);
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z'/%3E%3C/svg%3E");
  }

  .folder-btn.open::before {
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2'/%3E%3C/svg%3E");
  }

  .tree-dl-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 1.35rem;
    height: 1.25rem;
    padding: 0;
    border: none;
    border-radius: 4px;
    background: transparent;
    color: var(--color-text-muted);
    opacity: 0.22;
    flex-shrink: 0;
  }

  .tree-dl-btn:hover:not(:disabled) {
    background-color: var(--color-surface-elevated);
    color: var(--color-accent);
  }

  .tree-row:hover .tree-dl-btn,
  .tree-row:focus-within .tree-dl-btn,
  .tree-dl-btn:focus-visible {
    opacity: 1;
  }

  .row-dl-btn {
    color: var(--color-accent);
  }

  .row-dl-btn:hover {
    background-color: var(--color-accent-soft);
    border-color: rgb(91 140 255 / 0.35);
    color: var(--color-accent);
  }

  .files-pane {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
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

    .split-resizer {
      display: none;
    }

    .folders-pane {
      border-bottom: 1px solid var(--color-border);
    }
  }
</style>
