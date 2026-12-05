<script lang="ts">
  import { resource } from 'runed';
  import {
    ArrowDown,
    ArrowUp,
    ChevronDown,
    ChevronRight,
    Download,
    Folder,
    FolderDown,
    FolderSearch,
    Heart,
    History,
    LoaderCircle,
    RotateCcw,
    Search as SearchIcon,
    X,
  } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import { unwrap } from '$lib/api/client';
  import {
    listSearchGroupedResults,
    listSearchHistory,
    listSearchResults,
    listSearches,
    startSearch,
    stopSearch,
    upsertWishlist,
  } from '$lib/api/generated/sdk.gen';
  import type {
    SearchFolderGroupDto,
    SearchGroupedResultsPage,
    SearchHitDto,
    SearchHistoryDto,
    SearchResultsPage,
    SearchSessionDto,
    SearchUserGroupDto,
    StartSearchRequest,
  } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { formatAudioQuality, formatBytes, formatDuration, formatSpeed } from '$lib/utils/format';

  type SortCol =
    | ''
    | 'size'
    | 'bitrate'
    | 'quality'
    | 'duration'
    | 'filename'
    | 'dir'
    | 'ext'
    | 'username'
    | 'user'
    | 'country'
    | 'speed'
    | 'queue';

  let sessions = $state<SearchSessionDto[]>([]);
  let sessionsLoading = $state(true);
  let activeId = $state<string>(router.current.params['id'] ?? '');
  let viewMode = $state<'grouped' | 'flat'>('grouped');

  let queryInput = $state('');
  let modeInput = $state<NonNullable<StartSearchRequest['mode']>>('global');
  let targetInput = $state('');
  let starting = $state(false);
  let downloadingFolderKey = $state('');

  let showHistory = $state(false);
  let historyItems = $state<SearchHistoryDto[]>([]);

  let filterQInput = $state('');
  let filterExtInput = $state('');
  let filterMinBitrateInput = $state('');
  let filterQ = $state('');
  let filterExt = $state('');
  let filterMinBitrate = $state('');
  let filterSlot = $state<'' | 'true' | 'false'>('');
  let filterTimer: ReturnType<typeof setTimeout> | undefined;

  let sortBy = $state<SortCol>('quality');
  let sortDir = $state<'asc' | 'desc'>('desc');
  let offset = $state(0);

  let collapsedUsers = $state<Record<string, boolean>>({});
  let folderOverrides = $state<Record<string, boolean>>({});

  let pageLimit = $derived(viewMode === 'grouped' ? 30 : 100);

  function scheduleFilterApply(): void {
    clearTimeout(filterTimer);
    filterTimer = setTimeout(() => {
      filterQ = filterQInput;
      filterExt = filterExtInput;
      filterMinBitrate = filterMinBitrateInput;
      offset = 0;
    }, 150);
  }

  $effect(() => {
    return () => clearTimeout(filterTimer);
  });

  async function loadSessions(): Promise<void> {
    try {
      const res = await unwrap(listSearches());
      sessions = res.items ?? [];
      if (!activeId || !sessions.some((s) => s.id === activeId)) {
        activeId = sessions[0]?.id ?? '';
      }
    } catch {
      // Handled by global 401/toast if needed.
    } finally {
      sessionsLoading = false;
    }
  }

  $effect(() => {
    void loadSessions();
    const off = sse.on('search.updated', (ev) => {
      const idx = sessions.findIndex((s) => s.id === ev.search_id);
      if (idx >= 0) {
        const current = sessions[idx]!;
        sessions[idx] = {
          ...current,
          hit_count: ev.hit_count,
          peer_count: ev.peer_count,
          revision: ev.revision,
          idle: ev.idle,
        };
      } else {
        void loadSessions();
      }
      if (ev.search_id === activeId) {
        void groupedRes.refetch();
        void flatRes.refetch();
      }
    });
    return off;
  });

  function buildQueryParams(params: {
    offset: number;
    limit: number;
    sort: SortCol;
    dir: 'asc' | 'desc';
    q: string;
    ext: string;
    min_bitrate: number | undefined;
    slot_available: '' | 'true' | 'false';
  }) {
    const query: NonNullable<Parameters<typeof listSearchResults>[0]['query']> = {
      offset: params.offset,
      limit: params.limit,
      dir: params.dir,
    };
    if (params.sort) query.sort = params.sort;
    if (params.q) query.q = params.q;
    if (params.ext) query.ext = params.ext;
    if (params.min_bitrate !== undefined) query.min_bitrate = params.min_bitrate;
    if (params.slot_available) query.slot_available = params.slot_available;
    return query;
  }

  const groupedRes = resource(
    () => ({
      active: viewMode === 'grouped' && Boolean(activeId),
      id: activeId,
      offset,
      limit: 30,
      sort: sortBy,
      dir: sortDir,
      q: filterQ.trim(),
      ext: filterExt.trim().replace(/^\./, ''),
      min_bitrate: Number(filterMinBitrate) > 0 ? Number(filterMinBitrate) : undefined,
      slot_available: filterSlot,
    }),
    async (params, _prev, { signal }): Promise<SearchGroupedResultsPage> => {
      if (!params.active) {
        return {
          search_id: '',
          revision: 0,
          total_hits: 0,
          total_users: 0,
          total_folders: 0,
          offset: 0,
          limit: 30,
          users: [],
        };
      }
      return unwrap(
        listSearchGroupedResults({
          path: { id: params.id },
          query: buildQueryParams(params),
          signal,
        }),
      );
    },
  );

  const flatRes = resource(
    () => ({
      active: viewMode === 'flat' && Boolean(activeId),
      id: activeId,
      offset,
      limit: 100,
      sort: sortBy,
      dir: sortDir,
      q: filterQ.trim(),
      ext: filterExt.trim().replace(/^\./, ''),
      min_bitrate: Number(filterMinBitrate) > 0 ? Number(filterMinBitrate) : undefined,
      slot_available: filterSlot,
    }),
    async (params, _prev, { signal }): Promise<SearchResultsPage> => {
      if (!params.active) {
        return {
          search_id: '',
          revision: 0,
          total: 0,
          offset: 0,
          limit: 100,
          items: [],
        };
      }
      return unwrap(
        listSearchResults({
          path: { id: params.id },
          query: buildQueryParams(params),
          signal,
        }),
      );
    },
  );

  async function handleStartSearch(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    const q = queryInput.trim();
    if (!q) return;
    starting = true;
    try {
      const body: StartSearchRequest = { query: q, mode: modeInput };
      if (modeInput === 'room' && targetInput.trim()) body.room = targetInput.trim();
      if (modeInput === 'user' && targetInput.trim()) body.username = targetInput.trim();

      const sess = await unwrap(startSearch({ body }));
      sessions = [sess, ...sessions.filter((s) => s.id !== sess.id)];
      selectTab(sess.id);
      queryInput = '';
      showHistory = false;
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to start search');
    } finally {
      starting = false;
    }
  }

  async function handleCloseTab(id: string): Promise<void> {
    try {
      await unwrap(stopSearch({ path: { id } }));
      sessions = sessions.filter((s) => s.id !== id);
      if (activeId === id) {
        selectTab(sessions[0]?.id ?? '');
      }
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to stop search');
    }
  }

  function selectTab(id: string): void {
    activeId = id;
    offset = 0;
    collapsedUsers = {};
    folderOverrides = {};
    router.navigate('search', id ? { id } : undefined, true);
  }

  function setViewMode(mode: 'grouped' | 'flat'): void {
    if (viewMode === mode) return;
    viewMode = mode;
    offset = 0;
  }

  async function handleSaveWishlist(): Promise<void> {
    const active = sessions.find((s) => s.id === activeId);
    if (!active) return;
    try {
      await unwrap(upsertWishlist({ body: { query: active.query, auto_search: true } }));
      toasts.success(`Saved "${active.query}" to wishlists`);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to save wishlist');
    }
  }

  async function toggleHistory(): Promise<void> {
    showHistory = !showHistory;
    if (showHistory) {
      try {
        const res = await unwrap(listSearchHistory({ query: { limit: 30 } }));
        historyItems = res.items ?? [];
      } catch {
        historyItems = [];
      }
    }
  }

  function handleSort(col: string): void {
    const nextCol = col as SortCol;
    if (sortBy === nextCol) {
      sortDir = sortDir === 'asc' ? 'desc' : 'asc';
    } else {
      sortBy = nextCol;
      sortDir = nextCol === 'filename' || nextCol === 'dir' || nextCol === 'user' ? 'asc' : 'desc';
    }
    offset = 0;
  }

  async function downloadHit(hit: SearchHitDto): Promise<void> {
    await transfersStore.enqueue({
      username: hit.username,
      virt_path: hit.virt_path,
      size: hit.size,
    });
  }

  async function downloadSearchFolder(folder: SearchFolderGroupDto, key: string): Promise<void> {
    const files = folder.files ?? [];
    if (files.length === 0 || downloadingFolderKey) return;
    downloadingFolderKey = key;
    try {
      const reqs = files.map((f) => ({
        username: f.username,
        virt_path: f.virt_path,
        size: f.size,
      }));
      const label = folder.dir.split(/[\\/]/).filter(Boolean).pop() ?? (folder.dir || 'folder');
      await transfersStore.enqueueBatch(reqs, label);
    } finally {
      downloadingFolderKey = '';
    }
  }

  function clearFilters(): void {
    clearTimeout(filterTimer);
    filterQInput = '';
    filterExtInput = '';
    filterMinBitrateInput = '';
    filterQ = '';
    filterExt = '';
    filterMinBitrate = '';
    filterSlot = '';
    offset = 0;
  }

  function folderParts(dir: string): { name: string; parent: string } {
    if (!dir) return { name: '(root)', parent: '' };
    const parts = dir.split(/[\\/]/).filter(Boolean);
    if (parts.length === 0) return { name: dir, parent: '' };
    const name = parts[parts.length - 1]!;
    const parent = parts.slice(0, -1).join('/');
    return { name, parent };
  }

  function toggleUser(username: string): void {
    collapsedUsers = { ...collapsedUsers, [username]: !collapsedUsers[username] };
  }

  function isFolderCollapsed(ug: SearchUserGroupDto, key: string): boolean {
    if (key in folderOverrides) {
      return !folderOverrides[key];
    }
    return ug.folder_count > 3 || ug.file_count > 30;
  }

  function toggleFolder(ug: SearchUserGroupDto, key: string): void {
    const collapsedNow = isFolderCollapsed(ug, key);
    folderOverrides = { ...folderOverrides, [key]: collapsedNow };
  }

  function folderGroupKey(username: string, dir: string): string {
    return `${username}\0${dir}`;
  }

  function expandAllGroups(): void {
    collapsedUsers = {};
    const nextFolders: Record<string, boolean> = {};
    for (const u of userGroups) {
      for (const fg of u.folders ?? []) {
        nextFolders[folderGroupKey(u.username, fg.dir)] = true;
      }
    }
    folderOverrides = nextFolders;
  }

  function collapseAllGroups(): void {
    const nextUsers: Record<string, boolean> = {};
    for (const u of userGroups) {
      nextUsers[u.username] = true;
    }
    collapsedUsers = nextUsers;
    folderOverrides = {};
  }

  let flatRows = $derived(flatRes.current?.items ?? []);
  let flatTotalHits = $derived(flatRes.current?.total ?? 0);
  let userGroups = $derived(groupedRes.current?.users ?? []);
  let totalUsers = $derived(groupedRes.current?.total_users ?? 0);
  let totalFolders = $derived(groupedRes.current?.total_folders ?? 0);
  let groupedTotalHits = $derived(groupedRes.current?.total_hits ?? 0);
  let activeSession = $derived(sessions.find((s) => s.id === activeId));
  let activeTotal = $derived(viewMode === 'grouped' ? totalUsers : flatTotalHits);
  let hasActiveFilters = $derived(
    Boolean(filterQ.trim() || filterExt.trim() || Number(filterMinBitrate) > 0 || filterSlot),
  );
</script>

<section class="search-page" aria-label="Search">
  <form class="toolbar" onsubmit={handleStartSearch}>
    <input
      class="field query-input"
      type="search"
      bind:value={queryInput}
      placeholder="Search Soulseek network (e.g. boards of canada -flac)..."
      aria-label="Search query"
    />

    <select class="field" bind:value={modeInput} aria-label="Search mode">
      <option value="global">Global</option>
      <option value="buddy">Buddies</option>
      <option value="room">Room</option>
      <option value="user">User</option>
      <option value="wishlist">Wishlist</option>
    </select>

    {#if modeInput === 'room' || modeInput === 'user'}
      <input
        class="field"
        type="text"
        bind:value={targetInput}
        placeholder={modeInput === 'room' ? 'Room name' : 'Username'}
        aria-label={modeInput === 'room' ? 'Room name' : 'Username'}
      />
    {/if}

    <button type="submit" class="btn btn-primary" disabled={starting || !queryInput.trim()}>
      {#if starting}
        <span class="spin" aria-hidden="true"><LoaderCircle size={14} /></span>
        Starting...
      {:else}
        <SearchIcon size={14} />
        Search
      {/if}
    </button>

    <button type="button" class="btn" onclick={toggleHistory}>
      <History size={14} />
      History
    </button>
  </form>

  {#if showHistory}
    <div class="history-bar">
      <span class="history-label">Recent:</span>
      {#if historyItems.length === 0}
        <span class="muted">No recent searches</span>
      {:else}
        {#each historyItems as item (item.query)}
          <button
            type="button"
            class="btn btn-sm"
            onclick={() => {
              queryInput = item.query;
              showHistory = false;
            }}
          >
            {item.query}
          </button>
        {/each}
      {/if}
    </div>
  {/if}

  {#if sessions.length > 0}
    <div class="tab-strip" role="tablist" aria-label="Search sessions">
      {#each sessions as sess (sess.id)}
        {@const selected = sess.id === activeId}
        <div class="tab-item" class:selected>
          <button
            type="button"
            role="tab"
            class="tab-btn"
            aria-selected={selected}
            onclick={() => selectTab(sess.id)}
          >
            {#if !sess.idle}
              <span class="pulse-dot tab-live-dot" title="Receiving peer results"></span>
            {/if}
            <span class="tab-query">{sess.query}</span>
            <span class="badge tabular-nums">{sess.hit_count.toLocaleString()}</span>
          </button>
          <button
            type="button"
            class="tab-close"
            aria-label="Close search {sess.query}"
            onclick={() => handleCloseTab(sess.id)}
          >
            <X size={12} />
          </button>
        </div>
      {/each}
    </div>
  {/if}

  {#if activeSession}
    <div class="filter-bar">
      <div class="seg-group" role="group" aria-label="Result layout">
        <button
          type="button"
          class="seg-btn"
          class:active={viewMode === 'grouped'}
          onclick={() => setViewMode('grouped')}
        >
          Grouped
        </button>
        <button
          type="button"
          class="seg-btn"
          class:active={viewMode === 'flat'}
          onclick={() => setViewMode('flat')}
        >
          Flat
        </button>
      </div>

      <input
        class="field"
        type="search"
        bind:value={filterQInput}
        oninput={scheduleFilterApply}
        placeholder="Filter file, folder, or user..."
        aria-label="Filter results"
      />
      <input
        class="field ext-input"
        type="text"
        bind:value={filterExtInput}
        oninput={scheduleFilterApply}
        placeholder="ext (flac, mp3)"
        aria-label="Filter by extension"
      />
      <input
        class="field bitrate-input"
        type="number"
        min="0"
        bind:value={filterMinBitrateInput}
        oninput={scheduleFilterApply}
        placeholder="Min kbps"
        aria-label="Minimum bitrate"
      />
      <select
        class="field"
        bind:value={filterSlot}
        onchange={() => (offset = 0)}
        aria-label="Slot availability"
      >
        <option value="">Any slot</option>
        <option value="true">Free slot only</option>
        <option value="false">Queued only</option>
      </select>

      {#if hasActiveFilters}
        <button
          type="button"
          class="btn btn-sm"
          onclick={clearFilters}
          title="Clear active filters"
        >
          <RotateCcw size={12} />
          Clear
        </button>
      {/if}

      {#if viewMode === 'grouped'}
        <select
          class="field"
          bind:value={sortBy}
          onchange={() => (offset = 0)}
          aria-label="Sort user groups"
        >
          <option value="quality">Sort: Quality</option>
          <option value="speed">Sort: Speed</option>
          <option value="queue">Sort: Queue</option>
          <option value="user">Sort: User</option>
          <option value="size">Sort: Size</option>
          <option value="dir">Sort: Folder</option>
          <option value="country">Sort: Country</option>
        </select>
        <button
          type="button"
          class="btn btn-sm"
          title="Toggle sort direction"
          onclick={() => {
            sortDir = sortDir === 'asc' ? 'desc' : 'asc';
            offset = 0;
          }}
        >
          {#if sortDir === 'asc'}
            <ArrowUp size={13} />
          {:else}
            <ArrowDown size={13} />
          {/if}
        </button>
        {#if userGroups.length > 0}
          <button type="button" class="btn btn-sm" onclick={expandAllGroups}>Expand</button>
          <button type="button" class="btn btn-sm" onclick={collapseAllGroups}>Collapse</button>
        {/if}
      {/if}

      <div class="filter-spacer"></div>

      <button type="button" class="btn btn-sm" onclick={handleSaveWishlist}>
        <Heart size={13} />
        Save Wishlist
      </button>
    </div>

    {#snippet filenameCell(hit: SearchHitDto)}
      <span title={hit.virt_path}>{hit.filename}</span>
    {/snippet}

    {#snippet dirCell(hit: SearchHitDto)}
      <span class="muted" title={hit.dir}>{hit.dir}</span>
    {/snippet}

    {#snippet qualityCell(hit: SearchHitDto)}
      <span class="tabular-nums">{formatAudioQuality(hit)}</span>
    {/snippet}

    {#snippet sizeCell(hit: SearchHitDto)}
      <span class="tabular-nums">{formatBytes(hit.size)}</span>
    {/snippet}

    {#snippet durationCell(hit: SearchHitDto)}
      <span class="tabular-nums">{formatDuration(hit.duration)}</span>
    {/snippet}

    {#snippet userCell(hit: SearchHitDto)}
      <span class="user-cell">
        <span>{hit.username}</span>
        {#if hit.country}
          <span class="badge">{hit.country}</span>
        {/if}
      </span>
    {/snippet}

    {#snippet speedCell(hit: SearchHitDto)}
      <span class="tabular-nums">{formatSpeed(hit.upload_speed)}</span>
    {/snippet}

    {#snippet slotCell(hit: SearchHitDto)}
      {#if hit.slot_available}
        <span class="badge badge-ok">Free</span>
      {:else}
        <span class="badge badge-warn tabular-nums">Q:{hit.queue_len}</span>
      {/if}
    {/snippet}

    {#snippet actionsCell(hit: SearchHitDto)}
      <span class="row-actions">
        <button
          type="button"
          class="btn btn-sm btn-primary"
          title="Download file"
          onclick={() => downloadHit(hit)}
        >
          <Download size={12} />
        </button>
        <button
          type="button"
          class="btn btn-sm"
          title="Browse user shares"
          onclick={() => router.navigate('browse', { user: hit.username, path: hit.dir })}
        >
          <FolderSearch size={12} />
        </button>
      </span>
    {/snippet}

    {#if viewMode === 'grouped'}
      {#if groupedRes.loading && userGroups.length > 0}
        <div class="loading-bar" aria-hidden="true"></div>
      {/if}
      <div class="grouped-wrap">
        {#if userGroups.length === 0}
          {#if groupedRes.loading}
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
            <div class="state-center">
              <span class="state-icon"><SearchIcon size={26} /></span>
              <h3 class="state-title">No matching results</h3>
              <p class="state-hint">Try loosening or clearing your active filters.</p>
              <button type="button" class="btn btn-sm" onclick={clearFilters}>
                <RotateCcw size={12} />
                Clear filters
              </button>
            </div>
          {:else}
            <div class="state-center">
              <span class="state-icon"><SearchIcon size={26} /></span>
              <h3 class="state-title">No results found</h3>
              <p class="state-hint">No peers returned files matching “{activeSession.query}”.</p>
            </div>
          {/if}
        {:else}
          {#each userGroups as ug (ug.username)}
            {@const userCollapsed = Boolean(collapsedUsers[ug.username])}
            <section class="user-card">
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
                {#if ug.country}
                  <span class="badge">{ug.country}</span>
                {/if}
                {#if ug.slot_available}
                  <span class="badge badge-ok">Free</span>
                {:else}
                  <span class="badge badge-warn tabular-nums">Q:{ug.queue_len}</span>
                {/if}
                <span class="badge tabular-nums">{formatSpeed(ug.upload_speed)}</span>
                <span class="badge tabular-nums">{formatAudioQuality(ug)}</span>

                <div class="filter-spacer"></div>

                <span class="muted tabular-nums">
                  {ug.folder_count} folder{ug.folder_count === 1 ? '' : 's'} · {ug.file_count}
                  file{ug.file_count === 1 ? '' : 's'} · {formatBytes(ug.total_size)}
                </span>

                <button
                  type="button"
                  class="btn btn-sm"
                  title="Browse user shares"
                  onclick={(e) => {
                    e.stopPropagation();
                    router.navigate('browse', { user: ug.username });
                  }}
                >
                  <FolderSearch size={12} />
                  Browse
                </button>
              </div>

              {#if !userCollapsed}
                <div class="folders-list">
                  {#each ug.folders ?? [] as fg (fg.dir)}
                    {@const fKey = folderGroupKey(ug.username, fg.dir)}
                    {@const folderCollapsed = isFolderCollapsed(ug, fKey)}
                    {@const parts = folderParts(fg.dir)}
                    <div class="folder-block">
                      <div
                        class="folder-header clickable"
                        role="button"
                        tabindex="0"
                        aria-expanded={!folderCollapsed}
                        onclick={() => toggleFolder(ug, fKey)}
                        onkeydown={(e) => {
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault();
                            toggleFolder(ug, fKey);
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
                        <span class="folder-label" title={fg.dir || '(root)'}>
                          <strong class="folder-name">{parts.name}</strong>
                          {#if parts.parent}
                            <span class="folder-parent">{parts.parent}</span>
                          {/if}
                        </span>
                        <span class="badge tabular-nums">{formatAudioQuality(fg)}</span>
                        <span class="muted tabular-nums">
                          {fg.file_count} file{fg.file_count === 1 ? '' : 's'} ·{' '}
                          {formatBytes(fg.total_size)}
                        </span>

                        <div class="filter-spacer"></div>

                        <span class="row-actions">
                          <button
                            type="button"
                            class="btn btn-sm btn-primary"
                            title="Download all matching files in folder"
                            disabled={downloadingFolderKey === fKey}
                            onclick={(e) => {
                              e.stopPropagation();
                              void downloadSearchFolder(fg, fKey);
                            }}
                          >
                            {#if downloadingFolderKey === fKey}
                              <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span
                              >
                              Queueing...
                            {:else}
                              <FolderDown size={12} />
                              Download Folder
                            {/if}
                          </button>
                          <button
                            type="button"
                            class="btn btn-sm"
                            title="Browse folder"
                            onclick={(e) => {
                              e.stopPropagation();
                              router.navigate('browse', { user: ug.username, path: fg.dir });
                            }}
                          >
                            <FolderSearch size={12} />
                          </button>
                        </span>
                      </div>

                      {#if !folderCollapsed}
                        <table class="nested-table">
                          <tbody>
                            {#each fg.files ?? [] as hit (hit.virt_path)}
                              <tr ondblclick={() => downloadHit(hit)}>
                                <td class="col-file" title={hit.virt_path}>{hit.filename}</td>
                                <td class="col-qual tabular-nums">{formatAudioQuality(hit)}</td>
                                <td class="col-size tabular-nums">{formatBytes(hit.size)}</td>
                                <td class="col-dur tabular-nums">{formatDuration(hit.duration)}</td>
                                <td class="col-act">
                                  <button
                                    type="button"
                                    class="btn btn-sm btn-primary"
                                    title="Download file"
                                    onclick={() => downloadHit(hit)}
                                  >
                                    <Download size={12} />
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
    {:else}
      {@const columns: Array<TableColumn<SearchHitDto>> = [
        { key: 'filename', label: 'File', sortKey: 'filename', width: '24%', cell: filenameCell },
        { key: 'dir', label: 'Folder', sortKey: 'dir', width: '22%', cell: dirCell },
        { key: 'quality', label: 'Quality', sortKey: 'quality', width: '14%', cell: qualityCell },
        { key: 'size', label: 'Size', sortKey: 'size', align: 'right', width: '8%', cell: sizeCell },
        { key: 'duration', label: 'Length', sortKey: 'duration', align: 'right', width: '7%', cell: durationCell },
        { key: 'username', label: 'User', sortKey: 'user', width: '11%', cell: userCell },
        { key: 'speed', label: 'Speed', sortKey: 'speed', align: 'right', width: '8%', cell: speedCell },
        { key: 'queue', label: 'Slot', sortKey: 'queue', width: '6%', cell: slotCell },
        { key: 'actions', label: '', align: 'right', width: '78px', cell: actionsCell },
      ]}

      <DataTable
        rows={flatRows}
        rowKey={(h) => `${h.username}:${h.virt_path}`}
        {columns}
        {sortBy}
        {sortDir}
        loading={flatRes.loading}
        loadingText="Loading search results..."
        onSort={handleSort}
        onRowDoubleClick={downloadHit}
        emptyText={activeSession.idle
          ? 'No results matching filters'
          : 'Waiting for peers to reply...'}
      />
    {/if}

    <footer class="pager">
      <span class="muted tabular-nums">
        {#if viewMode === 'grouped'}
          Showing users {totalUsers === 0 ? 0 : offset + 1}–{Math.min(
            offset + pageLimit,
            totalUsers,
          )} of {totalUsers.toLocaleString()} ({totalFolders.toLocaleString()} folders ·{' '}
          {groupedTotalHits.toLocaleString()} hits)
        {:else}
          Showing {flatTotalHits === 0 ? 0 : offset + 1}–{Math.min(
            offset + pageLimit,
            flatTotalHits,
          )} of {flatTotalHits.toLocaleString()} hits ({activeSession.peer_count} peers)
        {/if}
      </span>
      <div class="pager-btns">
        <button
          type="button"
          class="btn btn-sm"
          disabled={offset === 0}
          onclick={() => (offset = Math.max(0, offset - pageLimit))}
        >
          Previous
        </button>
        <button
          type="button"
          class="btn btn-sm"
          disabled={offset + pageLimit >= activeTotal}
          onclick={() => (offset += pageLimit)}
        >
          Next
        </button>
      </div>
    </footer>
  {:else if sessionsLoading}
    <LoadingState title="Loading search sessions..." />
  {:else}
    <div class="state-center">
      <span class="state-icon"><SearchIcon size={30} /></span>
      <h3 class="state-title">Search the Soulseek Network</h3>
      <p class="state-hint">
        Type an artist, album, or track above. Tip: exclude terms with hyphens like <code>-mp3</code
        >.
      </p>
    </div>
  {/if}
</section>

<style>
  .search-page {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
  }

  .query-input {
    flex: 1;
    min-width: 14rem;
  }

  .tab-live-dot {
    color: var(--color-ok);
  }

  .history-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.375rem;
    padding: 0.5rem 0.875rem;
    background-color: var(--color-surface-elevated);
    border-bottom: 1px solid var(--color-border);
  }

  .history-label,
  .muted {
    color: var(--color-text-muted);
    font-size: 12px;
  }

  .tab-strip {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    overflow-x: auto;
    padding: 0.375rem 0.75rem 0;
    border-bottom: 1px solid var(--color-border);
    background-color: var(--color-bg);
  }

  .tab-item {
    display: inline-flex;
    align-items: center;
    border: 1px solid transparent;
    border-bottom: none;
    border-radius: 6px 6px 0 0;
    background-color: var(--color-surface);
  }

  .tab-item.selected {
    border-color: var(--color-border-strong);
    background-color: var(--color-surface-elevated);
  }

  .tab-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.375rem 0.55rem;
    border: none;
    background: transparent;
    font-size: 12.5px;
  }

  .tab-query {
    max-width: 12rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .tab-close {
    display: inline-flex;
    padding: 0.25rem 0.4rem 0.25rem 0.1rem;
    border: none;
    background: transparent;
    color: var(--color-text-dim);
  }

  .tab-close:hover {
    color: var(--color-text);
  }

  .filter-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
    padding: 0.5rem 0.875rem;
    background-color: var(--color-surface);
    border-bottom: 1px solid var(--color-border);
  }

  .ext-input {
    width: 7.5rem;
  }

  .bitrate-input {
    width: 6.5rem;
  }

  .filter-spacer {
    flex: 1;
  }

  .user-cell,
  .row-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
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

  .user-card {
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
    gap: 0.45rem;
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

  .user-link {
    border: none;
    background: transparent;
    padding: 0;
    color: var(--color-accent);
  }

  .user-link:hover {
    text-decoration: underline;
  }

  .user-title {
    font-weight: 600;
  }

  .folder-label {
    display: inline-flex;
    align-items: baseline;
    gap: 0.45rem;
    min-width: 0;
    max-width: 36rem;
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

  .pager {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.45rem 0.875rem;
    border-top: 1px solid var(--color-border);
    background-color: var(--color-surface);
  }

  .pager-btns {
    display: flex;
    gap: 0.4rem;
  }
</style>
