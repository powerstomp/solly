<script lang="ts">
  import { resource } from 'runed';
  import { Download, FolderSearch, Heart, History, Search as SearchIcon, X } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import { unwrap } from '$lib/api/client';
  import {
    listSearchHistory,
    listSearchResults,
    listSearches,
    startSearch,
    stopSearch,
    upsertWishlist,
  } from '$lib/api/generated/sdk.gen';
  import type {
    SearchHitDto,
    SearchHistoryDto,
    SearchSessionDto,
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
  let activeId = $state<string>(router.current.params['id'] ?? '');

  let queryInput = $state('');
  let modeInput = $state<NonNullable<StartSearchRequest['mode']>>('global');
  let targetInput = $state('');
  let starting = $state(false);

  let showHistory = $state(false);
  let historyItems = $state<SearchHistoryDto[]>([]);

  let filterQ = $state('');
  let filterExt = $state('');
  let filterMinBitrate = $state('');
  let filterSlot = $state<'' | 'true' | 'false'>('');
  let sortBy = $state<SortCol>('quality');
  let sortDir = $state<'asc' | 'desc'>('desc');
  let offset = $state(0);
  const limit = 100;

  async function loadSessions(): Promise<void> {
    try {
      const res = await unwrap(listSearches());
      sessions = res.items ?? [];
      if (!activeId || !sessions.some((s) => s.id === activeId)) {
        activeId = sessions[0]?.id ?? '';
      }
    } catch {
      // Handled by global 401/toast if needed.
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
        void resultsRes.refetch();
      }
    });
    return off;
  });

  const resultsRes = resource(
    () => ({
      id: activeId,
      offset,
      limit,
      sort: sortBy,
      dir: sortDir,
      q: filterQ.trim(),
      ext: filterExt.trim().replace(/^\./, ''),
      min_bitrate: Number(filterMinBitrate) > 0 ? Number(filterMinBitrate) : undefined,
      slot_available: filterSlot,
    }),
    async (params, _prev, { signal }) => {
      if (!params.id) {
        return {
          search_id: '',
          revision: 0,
          total: 0,
          offset: 0,
          limit,
          items: [] as SearchHitDto[],
        };
      }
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

      return unwrap(
        listSearchResults({
          path: { id: params.id },
          query,
          signal,
        }),
      );
    },
    { debounce: 150 },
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

  let rows = $derived(resultsRes.current?.items ?? []);
  let totalHits = $derived(resultsRes.current?.total ?? 0);
  let activeSession = $derived(sessions.find((s) => s.id === activeId));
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
      <SearchIcon size={14} />
      {starting ? 'Searching...' : 'Search'}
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
            <span class="tab-query">{sess.query}</span>
            <span class="badge tabular-nums">{sess.hit_count}</span>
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
      <input
        class="field"
        type="search"
        bind:value={filterQ}
        oninput={() => (offset = 0)}
        placeholder="Filter hits..."
        aria-label="Filter results"
      />
      <input
        class="field ext-input"
        type="text"
        bind:value={filterExt}
        oninput={() => (offset = 0)}
        placeholder="ext (flac, mp3)"
        aria-label="Filter by extension"
      />
      <input
        class="field bitrate-input"
        type="number"
        min="0"
        bind:value={filterMinBitrate}
        oninput={() => (offset = 0)}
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
      {rows}
      rowKey={(h) => `${h.username}:${h.virt_path}`}
      {columns}
      {sortBy}
      {sortDir}
      onSort={handleSort}
      onRowDoubleClick={downloadHit}
      emptyText={resultsRes.loading ? 'Searching peers...' : 'No results yet'}
    />

    <footer class="pager">
      <span class="muted tabular-nums">
        Showing {totalHits === 0 ? 0 : offset + 1}–{Math.min(offset + limit, totalHits)} of{' '}
        {totalHits.toLocaleString()} hits ({activeSession.peer_count} peers)
      </span>
      <div class="pager-btns">
        <button
          type="button"
          class="btn btn-sm"
          disabled={offset === 0}
          onclick={() => (offset = Math.max(0, offset - limit))}
        >
          Previous
        </button>
        <button
          type="button"
          class="btn btn-sm"
          disabled={offset + limit >= totalHits}
          onclick={() => (offset += limit)}
        >
          Next
        </button>
      </div>
    </footer>
  {:else}
    <div class="empty-state">
      <p>Start a search above to query the Soulseek network.</p>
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

  .empty-state {
    flex: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    color: var(--color-text-dim);
  }
</style>
