<script lang="ts">
  import { onMount } from 'svelte';
  import { fade, fly } from 'svelte/transition';
  import { Debounced, PersistedState, PressedKeys, resource, watch } from 'runed';
  import { SvelteMap, SvelteSet } from 'svelte/reactivity';
  import AlertCircle from '@lucide/svelte/icons/alert-circle';
  import ArrowUp from '@lucide/svelte/icons/arrow-up';
  import ChevronRight from '@lucide/svelte/icons/chevron-right';
  import FolderDown from '@lucide/svelte/icons/folder-down';
  import FolderOpen from '@lucide/svelte/icons/folder-open';
  import FolderTree from '@lucide/svelte/icons/folder-tree';
  import Info from '@lucide/svelte/icons/info';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import MessageSquare from '@lucide/svelte/icons/message-square';
  import RefreshCw from '@lucide/svelte/icons/refresh-cw';
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
  import Search from '@lucide/svelte/icons/search';
  import X from '@lucide/svelte/icons/x';
  import BrowseFilesPane from '$lib/components/browse/BrowseFilesPane.svelte';
  import BrowseTreePane from '$lib/components/browse/BrowseTreePane.svelte';
  import EmptyState from '$lib/components/EmptyState.svelte';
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
  } from '$lib/stores/browseTree';
  import { layout } from '$lib/stores/layout.svelte';
  import { router } from '$lib/stores/router.svelte';
  import { useSseEvent } from '$lib/stores/sseHooks';
  import { toasts } from '$lib/stores/toast.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';

  let usernameInput = $state(router.current.params['user'] ?? '');
  let activeUser = $state(router.current.params['user'] ?? '');
  let currentPath = $state(router.current.params['path'] ?? '');
  let folderFilterInput = $state('');
  const debouncedFilter = new Debounced(() => folderFilterInput, 120);
  let folderFilter = $derived(folderFilterInput.trim() ? debouncedFilter.current : '');
  let treeSearchInput = $state('');
  const debouncedTreeSearch = new Debounced(() => treeSearchInput.trim(), 200);
  let treeSearchQuery = $derived(treeSearchInput.trim() ? debouncedTreeSearch.current : '');
  let mobileTreeOpen = $state(false);

  const rememberedPaths = new Map<string, string>();

  let refreshSeq = $state(0);
  let forceNextRefresh = false;
  let downloadingFolder = $state('');

  const treeWidth = new PersistedState<number>('solly.browse_tree_width', 360);
  let resizingTree = $state(false);
  let resizeStartX = 0;
  let resizeStartWidth = 360;

  const keys = new PressedKeys();
  keys.onKeys(['Escape'], () => {
    if (mobileTreeOpen) {
      mobileTreeOpen = false;
    }
  });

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

  useSseEvent('browse.updated', (ev) => {
    // Avoid aborting an in-flight children request that is already waiting for this tree.
    if (ev.username === activeUser && !childrenRes.loading) {
      void childrenRes.refetch();
    }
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
    () => (activeUser ? { user: activeUser, path: currentPath, seq: refreshSeq } : null),
    async (params, _prev, { signal }) => {
      if (!params) return null;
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
      if (activeUser !== params.user) return res;
      childrenByParent.set(params.path, res.subfolders ?? []);
      if (params.path) {
        void syncTreeForPath(params.user, params.path);
      }
      return res;
    },
  );

  const searchTreeRes = resource(
    () => (activeUser && treeSearchQuery ? { user: activeUser, q: treeSearchQuery } : null),
    async (params, _prev, { signal }) => {
      if (!params) return null;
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
    mobileTreeOpen = false;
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
    mobileTreeOpen = false;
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

  const downloadingFiles = new SvelteSet<string>();

  async function downloadFile(file: RemoteFileDto): Promise<void> {
    if (!activeUser) return;
    const key = `${currentPath}\0${file.name}`;
    if (downloadingFiles.has(key)) return;
    downloadingFiles.add(key);
    try {
      await transfersStore.enqueue({
        username: activeUser,
        virt_path: joinVirtPath(currentPath, file.name),
        size: file.size,
      });
    } finally {
      downloadingFiles.delete(key);
    }
  }

  async function downloadMatchedFile(m: BrowseSearchHitDto): Promise<void> {
    if (!activeUser) return;
    const key = `${m.folder_path}\0${m.file.name}`;
    if (downloadingFiles.has(key)) return;
    downloadingFiles.add(key);
    try {
      await transfersStore.enqueue({
        username: activeUser,
        virt_path: joinVirtPath(m.folder_path, m.file.name),
        size: m.file.size,
      });
    } finally {
      downloadingFiles.delete(key);
    }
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

{#snippet treePane()}
  <BrowseTreePane
    {currentPath}
    {hasExpanded}
    showFilter={rootFolders.length > 0 || childrenByParent.size > 1}
    {folderFilterInput}
    folderFilterActive={Boolean(folderFilter.trim())}
    loadingRoot={loadingDirs.has('')}
    {treeRows}
    {downloadingFolder}
    onEnterFolder={enterFolder}
    onCollapseTree={collapseTree}
    onFolderFilterChange={(v) => (folderFilterInput = v)}
    onTreeClick={handleTreeClick}
  />
{/snippet}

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
        class:btn-icon={layout.isMobile}
        disabled={childrenRes.loading}
        onclick={handleRefresh}
        title="Fetch a fresh share list from this peer"
        aria-label="Refresh shares"
      >
        <span class:spin={childrenRes.loading}>
          <RefreshCw size={13} />
        </span>
        {#if !layout.isMobile}
          {childrenRes.loading ? 'Loading...' : 'Refresh'}
        {/if}
      </button>

      <button
        type="button"
        class="btn"
        class:btn-icon={layout.isMobile}
        title="View peer info & relationship"
        aria-label="User info"
        onclick={() => void userInfoModal.open(activeUser, currentPath)}
      >
        <Info size={13} />
        {#if !layout.isMobile}User Info{/if}
      </button>

      <button
        type="button"
        class="btn"
        class:btn-icon={layout.isMobile}
        title="Open direct message with peer"
        aria-label="Message peer"
        onclick={() => router.navigate('chat', { pm: activeUser })}
      >
        <MessageSquare size={13} />
        {#if !layout.isMobile}Message{/if}
      </button>

      <button
        type="button"
        class="btn btn-ghost"
        class:btn-icon={layout.isMobile}
        title="Unload browse cache and close session"
        aria-label="Close browse session"
        onclick={() => void closeActiveBrowse()}
      >
        <X size={13} />
        {#if !layout.isMobile}Close{/if}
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
            {layout.isMobile ? 'Download Folder' : 'Download Current Folder'}
          {/if}
        </button>
      {/if}
    {/if}
  {/snippet}

  {#if activeUser}
    <nav class="path-bar" aria-label="Folder breadcrumbs">
      {#if layout.isMobile}
        <button
          type="button"
          class="btn btn-sm"
          aria-expanded={mobileTreeOpen}
          onclick={() => (mobileTreeOpen = !mobileTreeOpen)}
        >
          <FolderTree size={13} />
          Folders
        </button>
      {/if}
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
        <EmptyState
          alert
          title="Could not load shares for {activeUser}"
          hint={childrenRes.error instanceof Error
            ? childrenRes.error.message
            : 'Failed to load shares'}
        >
          {#snippet icon()}<AlertCircle size={26} />{/snippet}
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
        </EmptyState>
      {:else}
        <div
          class="browse-split"
          class:mobile={layout.isMobile}
          style:--tree-width="{clampTreeWidth(treeWidth.current)}px"
        >
          {#if !layout.isMobile}
            {@render treePane()}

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
          {/if}

          <BrowseFilesPane
            {treeSearchQuery}
            searchMatches={searchTreeRes.current?.matches ?? []}
            searchLoading={searchTreeRes.loading}
            {currentPath}
            {currentFolderName}
            {files}
            {currentFolderBytes}
            childrenLoading={childrenRes.loading}
            hasTreeRows={treeRows.length > 0}
            downloadingKeys={downloadingFiles}
            onOpenSearchFolder={(p) => {
              treeSearchInput = '';
              enterFolder(p);
            }}
            onDownloadSearchHit={downloadMatchedFile}
            onDownloadFile={downloadFile}
          />
        </div>

        {#if layout.isMobile && mobileTreeOpen}
          <div
            class="tree-drawer-backdrop"
            role="presentation"
            transition:fade={{ duration: 140 }}
            onclick={() => (mobileTreeOpen = false)}
          ></div>
          <div
            class="tree-drawer"
            role="dialog"
            aria-label="Folder directory"
            transition:fly={{ x: -24, duration: 180 }}
          >
            <div class="tree-drawer-head">
              <strong>Folders</strong>
              <button
                type="button"
                class="btn btn-sm btn-ghost btn-icon"
                aria-label="Close folder drawer"
                onclick={() => (mobileTreeOpen = false)}
              >
                <X size={15} />
              </button>
            </div>
            <div class="tree-drawer-body">
              {@render treePane()}
            </div>
          </div>
        {/if}
      {/if}
    </div>
  {:else}
    <EmptyState
      title="Browse a Peer's Shared Library"
      hint="Enter a Soulseek username above, or click Browse from any search result, transfer, or buddy."
    >
      {#snippet icon()}<FolderOpen size={30} />{/snippet}
    </EmptyState>
  {/if}
</PageFrame>

<style>
  .user-input {
    width: 15rem;
    flex: 0 1 15rem;
  }

  .path-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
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
    flex: 1 1 10rem;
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

  .crumb {
    border: none;
    background: transparent;
    padding: 0.2rem 0.38rem;
    border-radius: var(--radius-xs);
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

  .browse-split.mobile {
    grid-template-columns: 1fr;
  }

  .split-resizer {
    border: none;
    padding: 0;
    margin: 0;
    width: 5px;
    cursor: col-resize;
    background-color: var(--color-border);
    transition: background-color var(--dur-fast) var(--ease-out);
  }

  .split-resizer:hover,
  .split-resizer.dragging,
  .split-resizer:focus-visible {
    background-color: var(--color-accent);
    outline: none;
  }

  .tree-drawer-backdrop {
    position: fixed;
    inset: 0;
    z-index: 42;
    background-color: var(--color-backdrop);
  }

  .tree-drawer {
    position: fixed;
    top: 0;
    bottom: 0;
    left: 0;
    width: min(86vw, 23rem);
    z-index: 48;
    background-color: var(--color-surface);
    border-right: 1px solid var(--color-border-strong);
    box-shadow: var(--shadow-modal);
    display: flex;
    flex-direction: column;
    padding-top: env(safe-area-inset-top);
    padding-bottom: env(safe-area-inset-bottom);
  }

  .tree-drawer-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.55rem 0.75rem;
    border-bottom: 1px solid var(--color-border);
  }

  .tree-drawer-body {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  @media (max-width: 760px) {
    .user-input {
      flex: 1 1 9rem;
    }

    .path-bar {
      padding: 0.45rem 0.75rem;
    }

    .share-search-box {
      width: 100%;
    }
  }
</style>
