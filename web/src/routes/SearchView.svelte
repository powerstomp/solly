<script lang="ts">
  import { onMount } from 'svelte';
  import { cubicOut } from 'svelte/easing';
  import { slide } from 'svelte/transition';
  import { Debounced, PressedKeys, resource, watch } from 'runed';
  import { SvelteMap, SvelteSet } from 'svelte/reactivity';
  import ArrowDown from '@lucide/svelte/icons/arrow-down';
  import ArrowUp from '@lucide/svelte/icons/arrow-up';
  import Download from '@lucide/svelte/icons/download';
  import Filter from '@lucide/svelte/icons/filter';
  import FolderSearch from '@lucide/svelte/icons/folder-search';
  import History from '@lucide/svelte/icons/history';
  import Layers from '@lucide/svelte/icons/layers';
  import List from '@lucide/svelte/icons/list';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Lock from '@lucide/svelte/icons/lock';
  import Pencil from '@lucide/svelte/icons/pencil';
  import RefreshCw from '@lucide/svelte/icons/refresh-cw';
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
  import SearchIcon from '@lucide/svelte/icons/search';
  import ClearableInput from '$lib/components/ClearableInput.svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import FolderContentsModal from '$lib/components/FolderContentsModal.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import Pager from '$lib/components/Pager.svelte';
  import SearchGroupedResults from '$lib/components/search/SearchGroupedResults.svelte';
  import SearchSessionTabs from '$lib/components/search/SearchSessionTabs.svelte';
  import { unwrap } from '$lib/api/client';
  import {
    listSearchGroupedResults,
    listSearchResults,
    startSearch,
  } from '$lib/api/generated/sdk.gen';
  import type {
    ListSearchResultsData,
    SearchFolderGroupDto,
    SearchGroupedResultsPage,
    SearchHitDto,
    SearchResultsPage,
    SearchSessionDto,
    SearchUserGroupDto,
    StartSearchRequest,
  } from '$lib/api/generated/types.gen';
  import { layout } from '$lib/stores/layout.svelte';
  import { uiPrefs } from '$lib/stores/preferences.svelte';
  import { router } from '$lib/stores/router.svelte';
  import { searchStateContext } from '$lib/stores/searchState.svelte';
  import { useSseEvent } from '$lib/stores/sseHooks';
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

  const searchState = searchStateContext.get();

  let activeId = $state<string>(router.current.params['id'] ?? '');

  onMount(() => {
    searchState.onSearchRoute = true;
    void searchState.sessionsRes.refetch();
    return () => {
      searchState.onSearchRoute = false;
    };
  });

  let queryInput = $state('');
  let modeInput = $state<NonNullable<StartSearchRequest['mode']>>('global');
  let targetInput = $state('');
  let starting = $state(false);
  let folderModal = $state<{
    open: boolean;
    username: string;
    folderPath: string;
    fallbackFiles: SearchHitDto[];
    childFolders: SearchFolderGroupDto[];
    initialDestSubdir: string;
  }>({
    open: false,
    username: '',
    folderPath: '',
    fallbackFiles: [],
    childFolders: [],
    initialDestSubdir: '',
  });

  let showHistory = $state(false);
  let mobileFiltersOpen = $state(false);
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

  let queryInputEl = $state<HTMLInputElement | undefined>();

  const keys = new PressedKeys();
  keys.onKeys(['Escape'], () => {
    if (mobileFiltersOpen) {
      mobileFiltersOpen = false;
    } else if (showHistory) {
      showHistory = false;
    }
  });

  watch(
    () =>
      [
        filterQ,
        filterPreset,
        filterSlot,
        filterRequireExt,
        uiPrefs.searchLayout,
        uiPrefs.rankSpec,
        uiPrefs.rankCutoff,
      ] as const,
    () => {
      offset = 0;
      hasPendingUpdates = false;
    },
    { lazy: true },
  );

  let sessions = $derived(searchState.sessions);
  let sessionsLoading = $derived(
    searchState.sessionsRes.loading && searchState.sessions.length === 0,
  );
  let historyItems = $derived(searchState.recentHistoryPills);

  watch(
    () => [router.current.params['id'] ?? '', sessions] as const,
    ([routeId, list]) => {
      if (routeId && list.some((s) => s.id === routeId)) {
        if (activeId !== routeId) {
          activeId = routeId;
        }
      } else if (!activeId || !list.some((s) => s.id === activeId)) {
        activeId = list[0]?.id ?? '';
      }
      searchState.activeSearchId = activeId;
      const cur = list.find((s) => s.id === activeId);
      if (cur) {
        searchState.markSessionSeen(cur.id, cur.hit_count);
      }
    },
  );

  useSseEvent('search.updated', (ev) => {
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

  function applyPendingUpdates(): void {
    hasPendingUpdates = false;
    if (activeSession) {
      searchState.markSessionSeen(activeSession.id, activeSession.hit_count);
    }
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
    rank_cutoff: number;
    q: string;
    ext: string;
    require_ext: string;
    slot: '' | 'true';
    min_bitrate: number | undefined;
  }): NonNullable<ListSearchResultsData['query']> {
    return {
      offset: params.offset,
      limit: params.limit,
      ...(params.sort ? { sort: params.sort, dir: params.dir } : {}),
      ...(params.sort === 'rank' && params.rank ? { rank: params.rank } : {}),
      rank_cutoff: params.rank_cutoff,
      ...(params.q ? { q: params.q } : {}),
      ...(params.ext ? { ext: params.ext } : {}),
      ...(params.require_ext ? { require_ext: params.require_ext } : {}),
      ...(params.slot === 'true' ? { slot_available: 'true' as const } : {}),
      ...(params.min_bitrate ? { min_bitrate: params.min_bitrate } : {}),
    };
  }

  const flatRes = resource(
    () =>
      uiPrefs.searchLayout === 'flat' && activeId
        ? {
            id: activeId,
            offset,
            limit: pageLimit,
            sort: sortBy,
            dir: sortDir,
            rank: uiPrefs.rankSpec,
            rank_cutoff: uiPrefs.rankCutoff,
            q: filterQ,
            ext: filterFormat,
            require_ext: filterRequireExt,
            slot: filterSlot,
            min_bitrate: filterMinBitrateNum,
          }
        : null,
    async (params, _prev, { signal }): Promise<SearchResultsPage | null> => {
      if (!params) return null;
      return unwrap(
        listSearchResults({
          path: { id: params.id },
          query: buildQueryParams(params),
          signal,
        }),
      );
    },
  );

  const groupedRes = resource(
    () =>
      uiPrefs.searchLayout === 'grouped' && activeId
        ? {
            id: activeId,
            offset,
            limit: pageLimit,
            sort: sortBy,
            dir: sortDir,
            rank: uiPrefs.rankSpec,
            rank_cutoff: uiPrefs.rankCutoff,
            q: filterQ,
            ext: filterFormat,
            require_ext: filterRequireExt,
            slot: filterSlot,
            min_bitrate: filterMinBitrateNum,
          }
        : null,
    async (params, _prev, { signal }): Promise<SearchGroupedResultsPage | null> => {
      if (!params) return null;
      return unwrap(
        listSearchGroupedResults({
          path: { id: params.id },
          query: buildQueryParams(params),
          signal,
        }),
      );
    },
  );

  watch(
    () => [flatRes.error, groupedRes.error] as const,
    ([flatErr, groupedErr]) => {
      const err = uiPrefs.searchLayout === 'grouped' ? groupedErr : flatErr;
      if (err) {
        toasts.error(err instanceof Error ? err.message : 'Failed to load search results');
      }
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
      searchState.upsertSession(sess);
      void searchState.historyRes.refetch();
      selectTab(sess.id);
      queryInput = '';
      showHistory = false;
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to start search');
    } finally {
      starting = false;
    }
  }

  const closingSessionIds = new SvelteSet<string>();
  const wishlistBusyIds = new SvelteSet<string>();

  async function handleCloseTab(id: string): Promise<void> {
    if (closingSessionIds.has(id)) return;
    closingSessionIds.add(id);
    try {
      const ok = await searchState.closeSession(id);
      if (ok && activeId === id) {
        selectTab(searchState.sessions[0]?.id ?? '');
      }
    } finally {
      closingSessionIds.delete(id);
    }
  }

  function selectTab(id: string): void {
    activeId = id;
    searchState.activeSearchId = id;
    const sess = searchState.sessions.find((s) => s.id === id);
    if (sess) {
      searchState.markSessionSeen(sess.id, sess.hit_count);
    }
    offset = 0;
    resultsAtTop = true;
    hasPendingUpdates = false;
    collapsedUsers.clear();
    folderOverrides.clear();
    router.navigate('search', id ? { id } : undefined, true);
  }

  function editActiveQuery(): void {
    if (!activeSession) return;
    queryInput = activeSession.query;
    if (
      activeSession.mode === 'global' ||
      activeSession.mode === 'buddy' ||
      activeSession.mode === 'room' ||
      activeSession.mode === 'user'
    ) {
      modeInput = activeSession.mode;
    }
    queueMicrotask(() => {
      queryInputEl?.focus();
      queryInputEl?.select();
    });
  }

  async function handleToggleWishlist(sess: SearchSessionDto): Promise<void> {
    if (wishlistBusyIds.has(sess.id)) return;
    wishlistBusyIds.add(sess.id);
    try {
      const res = await searchState.toggleWishlistQuery(sess.query, sess);
      if (res.newActiveId && res.newActiveId !== activeId) {
        selectTab(res.newActiveId);
      }
    } finally {
      wishlistBusyIds.delete(sess.id);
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

  const downloadingHits = new SvelteSet<string>();

  async function downloadHit(hit: SearchHitDto): Promise<void> {
    const key = `${hit.username}\0${hit.virt_path}`;
    if (downloadingHits.has(key)) return;
    downloadingHits.add(key);
    try {
      await transfersStore.enqueue({
        username: hit.username,
        virt_path: hit.virt_path,
        size: hit.size,
      });
    } finally {
      downloadingHits.delete(key);
    }
  }

  function openSearchFolderModal(
    username: string,
    folder: SearchFolderGroupDto,
    opts?: { childFolders?: SearchFolderGroupDto[]; initialDestSubdir?: string },
  ): void {
    if (!username || !folder.dir) return;
    folderModal = {
      open: true,
      username,
      folderPath: folder.dir,
      fallbackFiles: folder.files ?? [],
      childFolders: opts?.childFolders ?? [],
      initialDestSubdir: opts?.initialDestSubdir ?? '',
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
  let secondaryFilterCount = $derived(
    (filterPreset ? 1 : 0) + (freeSlotOnly ? 1 : 0) + (requireLogOnly ? 1 : 0),
  );
  let hasActiveFilters = $derived(Boolean(filterQ) || secondaryFilterCount > 0);
  let pagerSummary = $derived(
    uiPrefs.searchLayout === 'grouped'
      ? `Showing users ${totalUsers === 0 ? 0 : offset + 1}–${Math.min(
          offset + pageLimit,
          totalUsers,
        )} of ${totalUsers.toLocaleString()} (${activeSession?.peer_count ?? 0} peers · ${totalFolders.toLocaleString()} folders · ${groupedTotalHits.toLocaleString()} hits)`
      : `Showing ${flatTotalHits === 0 ? 0 : offset + 1}–${Math.min(
          offset + pageLimit,
          flatTotalHits,
        )} of ${flatTotalHits.toLocaleString()} hits (${activeSession?.peer_count ?? 0} peers)`,
  );
  let activeResultsError = $derived(
    uiPrefs.searchLayout === 'grouped' ? groupedRes.error : flatRes.error,
  );
</script>

{#snippet secondaryFilters()}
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
{/snippet}

<PageFrame label="Search" onSubmit={handleStartSearch}>
  {#snippet toolbar()}
    <input
      bind:this={queryInputEl}
      data-global-search-input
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

    <button
      type="button"
      class="btn"
      aria-expanded={showHistory}
      onclick={() => (showHistory = !showHistory)}
    >
      <History size={14} />
      {#if !layout.isMobile}History{/if}
    </button>
  {/snippet}

  <SearchSessionTabs
    {showHistory}
    {historyItems}
    historyTotal={searchState.history.length}
    {sessions}
    {activeId}
    closingIds={closingSessionIds}
    {wishlistBusyIds}
    isWishlisted={(q) => searchState.isWishlistedQuery(q)}
    unseenHits={(s) => searchState.unseenHitsFor(s)}
    hasPreferredAlert={(s) => searchState.hasUnseenPreferred(s)}
    onPickHistory={(q) => {
      queryInput = q;
      showHistory = false;
    }}
    onOpenAllHistory={() => {
      showHistory = false;
      router.navigate('wishlists');
    }}
    onSelectTab={selectTab}
    onCloseTab={handleCloseTab}
    onToggleWishlist={handleToggleWishlist}
  />

  {#if activeSession}
    <div class="filter-shell">
      <div class="filter-bar">
        <ClearableInput
          class="filter-text-input"
          compact
          showIcon
          value={filterQInput}
          placeholder="Filter file, folder, or user..."
          ariaLabel="Filter results"
          clearLabel="Clear text filter"
          onInput={(v) => (filterQInput = v)}
          onClear={() => {
            filterQInput = '';
            debouncedFilterQ.setImmediately('');
            offset = 0;
          }}
        />

        {#if layout.isMobile}
          <button
            type="button"
            class="btn btn-sm filter-chip"
            class:active={mobileFiltersOpen || secondaryFilterCount > 0}
            aria-expanded={mobileFiltersOpen}
            onclick={() => (mobileFiltersOpen = !mobileFiltersOpen)}
          >
            <Filter size={12} />
            Filters
            {#if secondaryFilterCount > 0}
              <span class="badge badge-accent tabular-nums">{secondaryFilterCount}</span>
            {/if}
          </button>
        {:else}
          {@render secondaryFilters()}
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

        <button
          type="button"
          class="btn btn-sm btn-ghost"
          title="Load this search query into the search box to adjust and re-run"
          onclick={editActiveQuery}
        >
          <Pencil size={12} />
          {#if !layout.isMobile}Edit query{/if}
        </button>

        <div class="layout-switch" role="group" aria-label="Results layout">
          <button
            type="button"
            class="btn btn-sm btn-ghost layout-btn"
            class:active={uiPrefs.searchLayout === 'grouped'}
            aria-pressed={uiPrefs.searchLayout === 'grouped'}
            title="Group results by user and folder (releases)"
            onclick={() => uiPrefs.setSearchLayout('grouped')}
          >
            <Layers size={12} />
            {#if !layout.isMobile}Grouped{/if}
          </button>
          <button
            type="button"
            class="btn btn-sm btn-ghost layout-btn"
            class:active={uiPrefs.searchLayout === 'flat'}
            aria-pressed={uiPrefs.searchLayout === 'flat'}
            title="Flat table of individual files (tracks)"
            onclick={() => uiPrefs.setSearchLayout('flat')}
          >
            <List size={12} />
            {#if !layout.isMobile}Flat{/if}
          </button>
        </div>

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
            <option value="quality">Sort: Quality</option>
            <option value="duration">Sort: Length</option>
            <option value="filename">Sort: File</option>
            <option value="dir">Sort: Folder</option>
            <option value="user">Sort: User</option>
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
        </div>

        {#if uiPrefs.searchLayout === 'grouped' && userGroups.length > 0 && !layout.isMobile}
          <button
            type="button"
            class="btn btn-sm btn-ghost"
            onclick={() => (allUsersCollapsed ? expandAllGroups() : collapseAllGroups())}
          >
            {allUsersCollapsed ? 'Expand all' : 'Collapse all'}
          </button>
        {/if}
      </div>

      {#if layout.isMobile && mobileFiltersOpen}
        <div class="mobile-filter-drawer" transition:slide={{ duration: 150, easing: cubicOut }}>
          {@render secondaryFilters()}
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
      {/if}
    </div>

    {#snippet filenameCell(hit: SearchHitDto)}
      <span class="search-file-cell" title={hit.virt_path}>
        <FileTypeIcon ext={hit.ext} name={hit.filename} />
        <span class="search-file-name">{hit.filename}</span>
        {#if hit.is_private}
          <span class="badge" title="Private / buddy-only share">
            <Lock size={10} />
          </span>
        {/if}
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
      {@const dlBusy = downloadingHits.has(`${hit.username}\0${hit.virt_path}`)}
      <span class="row-actions">
        <button
          type="button"
          class="btn btn-sm btn-ghost btn-icon row-dl-btn"
          disabled={dlBusy}
          title="Download file"
          aria-label="Download {hit.filename}"
          onclick={() => downloadHit(hit)}
        >
          {#if dlBusy}
            <span class="spin" aria-hidden="true"><LoaderCircle size={13} /></span>
          {:else}
            <Download size={13} />
          {/if}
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

    {#snippet flatMobileCard(hit: SearchHitDto)}
      <div class="mc-top">
        <span class="search-file-cell mc-title">
          <FileTypeIcon ext={hit.ext} name={hit.filename} />
          <span class="mc-name">{hit.filename}</span>
        </span>
        {@render slotCell(hit)}
      </div>
      <div class="muted mc-dir" title={hit.dir}>{hit.dir}</div>
      <div class="mc-bottom">
        <div class="mc-meta tabular-nums">
          <span>{formatAudioQuality(hit)}</span>
          <span>·</span>
          <span>{formatBytes(hit.size)}</span>
          <span>·</span>
          {@render userCell(hit)}
        </div>
        {@render actionsCell(hit)}
      </div>
    {/snippet}

    {#if activeResultsError && (uiPrefs.searchLayout === 'grouped' ? userGroups.length === 0 : flatRows.length === 0)}
      <EmptyState
        title="Failed to load search results"
        hint={activeResultsError instanceof Error
          ? activeResultsError.message
          : 'Unable to fetch search results'}
        alert
      >
        <button
          type="button"
          class="btn btn-primary"
          onclick={() => {
            if (uiPrefs.searchLayout === 'grouped') {
              void groupedRes.refetch();
            } else {
              void flatRes.refetch();
            }
          }}
        >
          Retry
        </button>
      </EmptyState>
    {:else if uiPrefs.searchLayout === 'grouped'}
      <SearchGroupedResults
        {activeSession}
        {userGroups}
        loading={groupedRes.loading}
        {hasActiveFilters}
        {downloadingHits}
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
        {#if !flatRes.loading && flatRows.length === 0 && hasActiveFilters}
          <EmptyState
            title="No results matching filters"
            hint="Adjust or clear your active filters to see all hits."
          >
            <button type="button" class="btn btn-sm" onclick={clearFilters}>
              <RotateCcw size={12} />
              Clear filters
            </button>
          </EmptyState>
        {:else}
          <DataTable
            rows={flatRows}
            rowKey={(h, i) => `${h.username}:${h.virt_path}:${i}`}
            rowClass={(h) => (h.is_preferred ? 'preferred-match' : '')}
            {columns}
            {sortBy}
            {sortDir}
            loading={flatRes.loading}
            loadingText="Loading search results..."
            mobileCard={flatMobileCard}
            onSort={handleSort}
            onRowDoubleClick={downloadHit}
            onScrollTopChange={(atTop) => {
              resultsAtTop = atTop;
            }}
            emptyText={activeSession.idle
              ? 'No results matching filters'
              : 'Waiting for peers to reply...'}
          />
        {/if}
      </section>
    {/if}

    <Pager
      summary={pagerSummary}
      {offset}
      limit={pageLimit}
      total={activeTotal}
      onPrev={() => (offset = Math.max(0, offset - pageLimit))}
      onNext={() => (offset += pageLimit)}
    />
  {:else if sessionsLoading}
    <LoadingState title="Loading search sessions..." />
  {:else if searchState.sessionsRes.error}
    <EmptyState
      title="Failed to load search sessions"
      hint={searchState.sessionsRes.error instanceof Error
        ? searchState.sessionsRes.error.message
        : 'Unable to reach daemon'}
      alert
    >
      <button
        type="button"
        class="btn btn-primary"
        onclick={() => void searchState.sessionsRes.refetch()}
      >
        Retry
      </button>
    </EmptyState>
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
  childFolders={folderModal.childFolders}
  initialDestSubdir={folderModal.initialDestSubdir}
  onClose={() => {
    folderModal = { ...folderModal, open: false };
  }}
/>

<style>
  .query-input {
    flex: 1 1 14rem;
    min-width: 10rem;
  }

  .filter-shell {
    position: relative;
  }

  .filter-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.4rem;
    padding: 0.42rem 0.875rem;
    background-color: var(--color-surface);
    border-bottom: 1px solid var(--color-border);
  }

  :global(.filter-text-input) {
    flex: 1 1 11rem;
    min-width: 8.5rem;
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

  .mobile-filter-drawer {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
    padding: 0.5rem 0.75rem;
    background-color: var(--color-surface-elevated);
    border-bottom: 1px solid var(--color-border);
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

  .sort-pair {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    flex-shrink: 0;
  }

  .layout-switch {
    display: inline-flex;
    align-items: center;
    padding: 0.1rem;
    border: 1px solid var(--color-border);
    border-radius: var(--radius-sm);
    background-color: var(--color-bg);
    flex-shrink: 0;
  }

  .layout-btn {
    min-height: 1.65rem;
    padding: 0.15rem 0.45rem;
    border: none;
    color: var(--color-text-muted);
  }

  .layout-btn.active {
    background-color: var(--color-accent-soft);
    color: var(--color-accent);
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

  .mc-top,
  .mc-bottom {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }

  .mc-title {
    min-width: 0;
    flex: 1;
  }

  .mc-name {
    font-size: 13px;
    font-weight: 500;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .mc-dir {
    font-size: 11.5px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .mc-meta {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.3rem;
    font-size: 12px;
    color: var(--color-text-muted);
    min-width: 0;
  }

  @media (max-width: 760px) {
    .filter-bar {
      padding: 0.42rem 0.75rem;
    }

    .filter-spacer {
      display: none;
    }
  }
</style>
