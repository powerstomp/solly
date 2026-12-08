<script lang="ts">
  import { Debounced, onClickOutside, resource, watch } from 'runed';
  import { SvelteMap, SvelteSet } from 'svelte/reactivity';
  import {
    ArrowDown,
    ArrowUp,
    Download,
    FolderSearch,
    History,
    LoaderCircle,
    RefreshCw,
    RotateCcw,
    Search as SearchIcon,
    SlidersHorizontal,
  } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import FolderContentsModal from '$lib/components/FolderContentsModal.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import RankingEditor from '$lib/components/RankingEditor.svelte';
  import SearchGroupedResults from '$lib/components/search/SearchGroupedResults.svelte';
  import SearchSessionTabs from '$lib/components/search/SearchSessionTabs.svelte';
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
    SearchResultsPage,
    SearchUserGroupDto,
    StartSearchRequest,
  } from '$lib/api/generated/types.gen';
  import { uiPrefs } from '$lib/stores/preferences.svelte';
  import { router } from '$lib/stores/router.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';
  import { formatAudioQuality, formatBytes, formatDuration, formatSpeed } from '$lib/utils/format';

  type SortCol =
    | ''
    | 'rank'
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

  type FilterPreset = '' | 'lossless' | 'flac' | 'mp3-hq' | 'mp3' | 'other-lossy';

  const FORMAT_PRESETS: Record<FilterPreset, { ext: string; minBitrate?: number }> = {
    '': { ext: '' },
    lossless: { ext: 'flac,wav,alac,aiff,ape,wv,dsf,dff' },
    flac: { ext: 'flac' },
    'mp3-hq': { ext: 'mp3', minBitrate: 320 },
    mp3: { ext: 'mp3' },
    'other-lossy': { ext: 'opus,ogg,aac,m4a' },
  };

  let activeId = $state<string>(router.current.params['id'] ?? '');

  let queryInput = $state('');
  let modeInput = $state<NonNullable<StartSearchRequest['mode']>>('global');
  let targetInput = $state('');
  let starting = $state(false);
  let folderModal = $state<{
    open: boolean;
    username: string;
    folderPath: string;
    fallbackFiles: SearchHitDto[];
  }>({
    open: false,
    username: '',
    folderPath: '',
    fallbackFiles: [],
  });

  let showHistory = $state(false);
  let showRankPopover = $state(false);
  let rankBox = $state<HTMLElement | undefined>();
  let rankToggleBtn = $state<HTMLButtonElement | undefined>();
  let hasPendingUpdates = $state(false);
  let hoveringResults = $state(false);
  let resultsAtTop = $state(true);

  let filterQInput = $state('');
  let filterPreset = $state<FilterPreset>('');
  let freeSlotOnly = $state(false);
  let requireLogOnly = $state(false);

  const debouncedFilterQ = new Debounced(() => filterQInput.trim(), 150);
  let filterQ = $derived(filterQInput.trim() ? debouncedFilterQ.current : '');
  let filterFormat = $derived(FORMAT_PRESETS[filterPreset].ext);
  let filterMinBitrateNum = $derived(FORMAT_PRESETS[filterPreset].minBitrate);
  let filterSlot = $derived<'' | 'true'>(freeSlotOnly ? 'true' : '');
  let filterRequireExt = $derived(requireLogOnly ? 'log' : '');

  let sortBy = $state<SortCol>('rank');
  let sortDir = $state<'asc' | 'desc'>('desc');
  let offset = $state(0);

  const collapsedUsers = new SvelteSet<string>();
  const folderOverrides = new SvelteMap<string, boolean>();

  let pageLimit = $derived(uiPrefs.searchLayout === 'grouped' ? 30 : 100);

  onClickOutside(
    () => rankBox,
    (event) => {
      if (rankToggleBtn && event.target instanceof Node && rankToggleBtn.contains(event.target)) {
        return;
      }
      showRankPopover = false;
    },
  );

  watch(
    () =>
      [
        filterQ,
        filterPreset,
        filterSlot,
        filterRequireExt,
        uiPrefs.searchLayout,
        uiPrefs.rankSpec,
      ] as const,
    () => {
      offset = 0;
      hasPendingUpdates = false;
    },
    { lazy: true },
  );

  const sessionsRes = resource(
    () => null,
    async (_v, _prev, { signal }) => {
      const res = await unwrap(listSearches({ signal }));
      const items = res.items ?? [];
      if (!activeId || !items.some((s) => s.id === activeId)) {
        activeId = items[0]?.id ?? '';
      }
      return items;
    },
    { once: true },
  );

  let sessions = $derived(sessionsRes.current ?? []);
  let sessionsLoading = $derived(sessionsRes.loading && !sessionsRes.current);

  const historyRes = resource(
    () => showHistory,
    async (open, _prev, { signal }) => {
      if (!open) return [];
      const res = await unwrap(listSearchHistory({ query: { limit: 30 }, signal }));
      return res.items ?? [];
    },
  );

  let historyItems = $derived(historyRes.current ?? []);

  $effect(() => {
    return sse.on('search.updated', (ev) => {
      const idx = sessions.findIndex((s) => s.id === ev.search_id);
      if (idx >= 0) {
        const next = sessions.slice();
        next[idx] = {
          ...next[idx]!,
          hit_count: ev.hit_count,
          peer_count: ev.peer_count,
          revision: ev.revision,
          idle: ev.idle,
        };
        sessionsRes.mutate(next);
      } else {
        void sessionsRes.refetch();
      }
      if (ev.search_id === activeId) {
        const isEmpty =
          uiPrefs.searchLayout === 'grouped' ? userGroups.length === 0 : flatRows.length === 0;
        const isAtTop = offset === 0 && resultsAtTop;
        if (isEmpty || (isAtTop && !hoveringResults)) {
          hasPendingUpdates = false;
          if (uiPrefs.searchLayout === 'grouped') {
            void groupedRes.refetch();
          } else {
            void flatRes.refetch();
          }
        } else {
          hasPendingUpdates = true;
        }
      }
    });
  });

  function applyPendingUpdates(): void {
    hasPendingUpdates = false;
    if (uiPrefs.searchLayout === 'grouped') {
      void groupedRes.refetch();
    } else {
      void flatRes.refetch();
    }
  }

  function buildQueryParams(params: {
    offset: number;
    limit: number;
    sort: SortCol;
    dir: 'asc' | 'desc';
    rank: string;
    q: string;
    ext: string;
    require_ext: string;
    min_bitrate: number | undefined;
    slot_available: '' | 'true' | 'false';
  }) {
    const query: NonNullable<Parameters<typeof listSearchResults>[0]['query']> = {
      offset: params.offset,
      limit: params.limit,
      dir: params.dir,
    };
    if (params.sort) query.sort = params.sort;
    if (params.sort === 'rank' && params.rank) query.rank = params.rank;
    if (params.q) query.q = params.q;
    if (params.ext) query.ext = params.ext;
    if (params.require_ext) query.require_ext = params.require_ext;
    if (params.min_bitrate !== undefined) query.min_bitrate = params.min_bitrate;
    if (params.slot_available) query.slot_available = params.slot_available;
    return query;
  }

  const groupedRes = resource(
    () => ({
      active: uiPrefs.searchLayout === 'grouped' && Boolean(activeId),
      id: activeId,
      offset,
      limit: 30,
      sort: sortBy,
      dir: sortDir,
      rank: sortBy === 'rank' ? uiPrefs.rankSpec : '',
      q: filterQ,
      ext: filterFormat,
      require_ext: filterRequireExt,
      min_bitrate: filterMinBitrateNum,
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
      active: uiPrefs.searchLayout === 'flat' && Boolean(activeId),
      id: activeId,
      offset,
      limit: 100,
      sort: sortBy,
      dir: sortDir,
      rank: sortBy === 'rank' ? uiPrefs.rankSpec : '',
      q: filterQ,
      ext: filterFormat,
      require_ext: filterRequireExt,
      min_bitrate: filterMinBitrateNum,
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
      sessionsRes.mutate([sess, ...sessions.filter((s) => s.id !== sess.id)]);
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
      const next = sessions.filter((s) => s.id !== id);
      sessionsRes.mutate(next);
      if (activeId === id) {
        selectTab(next[0]?.id ?? '');
      }
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to stop search');
    }
  }

  function selectTab(id: string): void {
    activeId = id;
    offset = 0;
    resultsAtTop = true;
    hasPendingUpdates = false;
    collapsedUsers.clear();
    folderOverrides.clear();
    router.navigate('search', id ? { id } : undefined, true);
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

  function openSearchFolderModal(username: string, folder: SearchFolderGroupDto): void {
    if (!username || !folder.dir) return;
    folderModal = {
      open: true,
      username,
      folderPath: folder.dir,
      fallbackFiles: folder.files ?? [],
    };
  }

  function clearFilters(): void {
    filterQInput = '';
    debouncedFilterQ.setImmediately('');
    filterPreset = '';
    freeSlotOnly = false;
    requireLogOnly = false;
    offset = 0;
  }

  function toggleUser(username: string): void {
    if (collapsedUsers.has(username)) {
      collapsedUsers.delete(username);
    } else {
      collapsedUsers.add(username);
    }
  }

  function isFolderCollapsed(ug: SearchUserGroupDto, key: string): boolean {
    if (folderOverrides.has(key)) {
      return !folderOverrides.get(key);
    }
    return ug.folder_count > 3 || ug.file_count > 30;
  }

  function toggleFolder(ug: SearchUserGroupDto, key: string): void {
    folderOverrides.set(key, isFolderCollapsed(ug, key));
  }

  function folderGroupKey(username: string, dir: string): string {
    return `${username}\0${dir}`;
  }

  function expandAllGroups(): void {
    collapsedUsers.clear();
    folderOverrides.clear();
    for (const u of userGroups) {
      for (const fg of u.folders ?? []) {
        folderOverrides.set(folderGroupKey(u.username, fg.dir), true);
      }
    }
  }

  function collapseAllGroups(): void {
    collapsedUsers.clear();
    for (const u of userGroups) {
      collapsedUsers.add(u.username);
    }
    folderOverrides.clear();
  }

  let flatRows = $derived(flatRes.current?.items ?? []);
  let flatTotalHits = $derived(flatRes.current?.total ?? 0);
  let userGroups = $derived(groupedRes.current?.users ?? []);
  let allUsersCollapsed = $derived(
    userGroups.length > 0 && userGroups.every((ug) => collapsedUsers.has(ug.username)),
  );
  let totalUsers = $derived(groupedRes.current?.total_users ?? 0);
  let totalFolders = $derived(groupedRes.current?.total_folders ?? 0);
  let groupedTotalHits = $derived(groupedRes.current?.total_hits ?? 0);
  let activeSession = $derived(sessions.find((s) => s.id === activeId));
  let activeTotal = $derived(uiPrefs.searchLayout === 'grouped' ? totalUsers : flatTotalHits);
  let hasActiveFilters = $derived(
    Boolean(filterQ || filterPreset || freeSlotOnly || requireLogOnly),
  );
</script>

<PageFrame label="Search" onSubmit={handleStartSearch}>
  {#snippet toolbar()}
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

    <button type="button" class="btn" onclick={() => (showHistory = !showHistory)}>
      <History size={14} />
      History
    </button>
  {/snippet}

  <SearchSessionTabs
    {showHistory}
    {historyItems}
    {sessions}
    {activeId}
    hasActiveSession={Boolean(activeSession)}
    onPickHistory={(q) => {
      queryInput = q;
      showHistory = false;
    }}
    onSelectTab={selectTab}
    onCloseTab={handleCloseTab}
    onSaveWishlist={handleSaveWishlist}
  />

  {#if activeSession}
    <div class="filter-shell">
      <div class="filter-bar">
        <input
          class="field field-sm filter-text-input"
          type="search"
          bind:value={filterQInput}
          placeholder="Filter file, folder, or user..."
          aria-label="Filter results"
        />

        <select
          class="field field-sm filter-select"
          bind:value={filterPreset}
          onchange={() => (offset = 0)}
          aria-label="Format and quality filter"
        >
          <option value="">All formats</option>
          <option value="lossless">Lossless</option>
          <option value="flac">FLAC</option>
          <option value="mp3-hq">MP3 320+</option>
          <option value="mp3">All MP3</option>
          <option value="other-lossy">Opus / OGG / AAC</option>
        </select>

        <button
          type="button"
          class="btn btn-sm filter-chip"
          class:active={freeSlotOnly}
          aria-pressed={freeSlotOnly}
          onclick={() => {
            freeSlotOnly = !freeSlotOnly;
            offset = 0;
          }}
          title="Show only peers with an open upload slot"
        >
          Free slot
        </button>

        <button
          type="button"
          class="btn btn-sm filter-chip"
          class:active={requireLogOnly}
          aria-pressed={requireLogOnly}
          onclick={() => {
            requireLogOnly = !requireLogOnly;
            offset = 0;
          }}
          title="Only show folders containing a .log file"
        >
          Has .log
        </button>

        {#if hasActiveFilters}
          <button
            type="button"
            class="btn btn-sm btn-ghost"
            onclick={clearFilters}
            title="Clear active filters"
          >
            <RotateCcw size={12} />
            Clear
          </button>
        {/if}

        {#if hasPendingUpdates}
          <button
            type="button"
            class="btn btn-sm refresh-pill"
            onclick={applyPendingUpdates}
            title="New search results arrived — click to refresh view"
          >
            <RefreshCw size={12} />
            New results
          </button>
        {/if}

        <div class="filter-spacer"></div>

        <div class="sort-pair">
          <select
            class="field field-sm filter-select"
            bind:value={sortBy}
            onchange={() => (offset = 0)}
            aria-label="Sort results"
          >
            <option value="rank">Sort: Recommended</option>
            <option value="speed">Sort: Speed</option>
            <option value="queue">Sort: Queue</option>
            <option value="size">Sort: Size</option>
          </select>
          {#if sortBy !== 'rank'}
            <button
              type="button"
              class="btn btn-sm btn-icon"
              title="Toggle sort direction"
              aria-label="Toggle sort direction"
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
          {/if}
          <button
            type="button"
            bind:this={rankToggleBtn}
            class="btn btn-sm btn-ghost btn-icon"
            class:rank-btn-active={showRankPopover}
            title="Configure ranking priority"
            aria-label="Configure ranking priority"
            aria-expanded={showRankPopover}
            onclick={() => (showRankPopover = !showRankPopover)}
          >
            <SlidersHorizontal size={13} />
          </button>
        </div>

        {#if uiPrefs.searchLayout === 'grouped' && userGroups.length > 0}
          <button
            type="button"
            class="btn btn-sm btn-ghost"
            onclick={() => (allUsersCollapsed ? expandAllGroups() : collapseAllGroups())}
          >
            {allUsersCollapsed ? 'Expand all' : 'Collapse all'}
          </button>
        {/if}
      </div>

      {#if showRankPopover}
        <div class="rank-popover panel" bind:this={rankBox}>
          <div class="rank-popover-head">
            <strong>Search Ranking Rules</strong>
            <button
              type="button"
              class="btn btn-sm btn-ghost"
              onclick={() => {
                showRankPopover = false;
                router.navigate('settings');
              }}
            >
              All display settings
            </button>
          </div>
          <RankingEditor compact />
        </div>
      {/if}
    </div>

    {#snippet filenameCell(hit: SearchHitDto)}
      <span class="search-file-cell" title={hit.virt_path}>
        <FileTypeIcon ext={hit.ext} name={hit.filename} />
        <span class="search-file-name">{hit.filename}</span>
      </span>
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
        <button
          type="button"
          class="user-link"
          onclick={() => void userInfoModal.open(hit.username, hit.dir)}
        >
          {hit.username}
        </button>
        {#if hit.is_buddy}
          <span class="badge badge-accent">Buddy</span>
        {/if}
        {#if hit.country}
          <span class="muted">{hit.country}</span>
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
          class="btn btn-sm btn-ghost btn-icon row-dl-btn"
          title="Download file"
          aria-label="Download {hit.filename}"
          onclick={() => downloadHit(hit)}
        >
          <Download size={13} />
        </button>
        <button
          type="button"
          class="btn btn-sm btn-ghost btn-icon"
          title="Browse user shares"
          aria-label="Browse {hit.username}'s shares"
          onclick={() => router.navigate('browse', { user: hit.username, path: hit.dir })}
        >
          <FolderSearch size={13} />
        </button>
      </span>
    {/snippet}

    {#if uiPrefs.searchLayout === 'grouped'}
      <SearchGroupedResults
        {activeSession}
        {userGroups}
        loading={groupedRes.loading}
        {hasActiveFilters}
        isUserCollapsed={(u) => collapsedUsers.has(u)}
        {isFolderCollapsed}
        {folderGroupKey}
        onToggleUser={toggleUser}
        onToggleFolder={toggleFolder}
        onClearFilters={clearFilters}
        onDownloadHit={downloadHit}
        onOpenFolderModal={openSearchFolderModal}
        onPointerHoverChange={(h) => (hoveringResults = h)}
        onScrollTopChange={(atTop) => (resultsAtTop = atTop)}
      />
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

      <section
        class="results-stage"
        aria-label="Flat search results"
        onpointerenter={() => (hoveringResults = true)}
        onpointerleave={() => (hoveringResults = false)}
      >
        <DataTable
          rows={flatRows}
          rowKey={(h, i) => `${h.username}:${h.virt_path}:${i}`}
          {columns}
          {sortBy}
          {sortDir}
          loading={flatRes.loading}
          loadingText="Loading search results..."
          onSort={handleSort}
          onRowDoubleClick={downloadHit}
          onScrollTopChange={(atTop) => {
            resultsAtTop = atTop;
          }}
          emptyText={activeSession.idle
            ? 'No results matching filters'
            : 'Waiting for peers to reply...'}
        />
      </section>
    {/if}

    <footer class="pager">
      <span class="muted tabular-nums">
        {#if uiPrefs.searchLayout === 'grouped'}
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
    <EmptyState
      title="Search the Soulseek Network"
      hint="Type an artist, album, or track above. Tip: exclude terms with hyphens like -mp3."
    >
      {#snippet icon()}<SearchIcon size={30} />{/snippet}
    </EmptyState>
  {/if}
</PageFrame>

<FolderContentsModal
  open={folderModal.open}
  username={folderModal.username}
  folderPath={folderModal.folderPath}
  preferredExts={filterFormat ? filterFormat.split(',') : []}
  fallbackFiles={folderModal.fallbackFiles}
  onClose={() => {
    folderModal = { ...folderModal, open: false };
  }}
/>

<style>
  .query-input {
    flex: 1;
    min-width: 14rem;
  }

  .muted {
    color: var(--color-text-muted);
    font-size: 12px;
  }

  .filter-shell {
    position: relative;
  }

  .filter-bar {
    display: flex;
    flex-wrap: nowrap;
    align-items: center;
    gap: 0.4rem;
    padding: 0.42rem 0.875rem;
    background-color: var(--color-surface);
    border-bottom: 1px solid var(--color-border);
    overflow-x: auto;
  }

  .filter-text-input {
    flex: 1 1 11rem;
    min-width: 9rem;
    max-width: 19rem;
  }

  .filter-select {
    flex-shrink: 0;
  }

  .filter-chip {
    background-color: var(--color-bg);
    color: var(--color-text-muted);
    flex-shrink: 0;
  }

  .filter-chip.active {
    background-color: var(--color-accent-soft);
    border-color: var(--color-accent);
    color: var(--color-accent);
  }

  .refresh-pill {
    background-color: var(--color-accent-soft);
    border-color: var(--color-accent-border);
    color: var(--color-accent);
    flex-shrink: 0;
  }

  .refresh-pill:hover {
    background-color: var(--color-accent-soft-hover);
  }

  .rank-btn-active {
    background-color: var(--color-accent-soft);
    color: var(--color-accent);
  }

  .rank-popover {
    position: absolute;
    top: calc(100% + 0.35rem);
    right: 0.875rem;
    z-index: 30;
    width: min(30rem, calc(100vw - 2rem));
    padding: 0.75rem;
    box-shadow: var(--shadow-popover);
  }

  .rank-popover-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    margin-bottom: 0.5rem;
  }

  .rank-popover-head strong {
    font-size: 13px;
  }

  .sort-pair {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    flex-shrink: 0;
  }

  .filter-spacer {
    flex: 1;
  }

  .results-stage {
    position: relative;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  .row-dl-btn {
    color: var(--color-accent);
  }

  :global(tr:hover) .row-dl-btn,
  .row-dl-btn:hover {
    background-color: var(--color-accent-soft);
    border-color: var(--color-accent-border);
    color: var(--color-accent);
  }

  .user-cell,
  .row-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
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
