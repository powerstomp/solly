<script lang="ts">
  import { useInterval } from 'runed';
  import { SvelteSet } from 'svelte/reactivity';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Pencil from '@lucide/svelte/icons/pencil';
  import Play from '@lucide/svelte/icons/play';
  import Plus from '@lucide/svelte/icons/plus';
  import Trash2 from '@lucide/svelte/icons/trash-2';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import { unwrap } from '$lib/api/client';
  import { startSearch } from '$lib/api/generated/sdk.gen';
  import type { WishlistDto } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { searchStateContext } from '$lib/stores/searchState.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import {
    formatCountdown,
    formatDateTime,
    formatFullDateTime,
    formatIntervalSec,
  } from '$lib/utils/format';

  const searchState = searchStateContext.get();

  let newQuery = $state('');
  let autoSearch = $state(true);
  let editingWishlistId = $state('');
  let editingQuery = $state('');
  let editingAuto = $state(true);
  const busyKeys = new SvelteSet<string>();
  let addingWishlist = $state(false);
  let clearingHistory = $state(false);
  let now = $state(new Date());

  useInterval(5000, {
    callback: () => {
      now = new Date();
    },
  });

  let wishlists = $derived(searchState.wishlists);
  let history = $derived(searchState.history);
  let intervalSec = $derived(searchState.wishlistIntervalSec);
  let nextRunAt = $derived(searchState.wishlistNextRunAt);
  let wishlistsLoading = $derived(searchState.wishlistsRes.loading && wishlists.length === 0);
  let historyLoading = $derived(searchState.historyRes.loading && history.length === 0);

  let scheduleSummary = $derived.by(() => {
    if (intervalSec <= 0) return '';
    const cd = formatCountdown(nextRunAt, now);
    return cd
      ? `Every ${formatIntervalSec(intervalSec)} · next ${cd}`
      : `Every ${formatIntervalSec(intervalSec)}`;
  });

  async function addWishlist(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    const q = newQuery.trim();
    if (!q || addingWishlist) return;
    addingWishlist = true;
    try {
      const saved = await searchState.saveWishlist({ query: q, auto_search: autoSearch });
      if (saved) {
        newQuery = '';
        toasts.success(`Added wishlist "${q}"`);
      }
    } finally {
      addingWishlist = false;
    }
  }

  function startEdit(w: WishlistDto): void {
    editingWishlistId = w.id;
    editingQuery = w.query;
    editingAuto = w.auto_search;
  }

  function cancelEdit(): void {
    editingWishlistId = '';
  }

  async function saveEdit(w: WishlistDto): Promise<void> {
    const q = editingQuery.trim();
    if (!q) return;
    const key = `edit:${w.id}`;
    if (busyKeys.has(key)) return;
    busyKeys.add(key);
    try {
      const saved = await searchState.saveWishlist({
        id: w.id,
        query: q,
        auto_search: editingAuto,
        filter_json: w.filter_json,
      });
      if (saved) {
        editingWishlistId = '';
        toasts.success(`Updated wishlist "${saved.query}"`);
      }
    } finally {
      busyKeys.delete(key);
    }
  }

  async function toggleAuto(w: WishlistDto): Promise<void> {
    const key = `auto:${w.id}`;
    if (busyKeys.has(key)) return;
    busyKeys.add(key);
    try {
      await searchState.saveWishlist({
        id: w.id,
        query: w.query,
        auto_search: !w.auto_search,
        filter_json: w.filter_json,
      });
    } finally {
      busyKeys.delete(key);
    }
  }

  async function removeWishlist(id: string): Promise<void> {
    const key = `del:${id}`;
    if (busyKeys.has(key)) return;
    busyKeys.add(key);
    try {
      await searchState.removeWishlist(id);
    } finally {
      busyKeys.delete(key);
    }
  }

  async function openWishlist(w: WishlistDto): Promise<void> {
    const key = `w:${w.id}`;
    if (busyKeys.has(key)) return;
    busyKeys.add(key);
    try {
      const sess = await searchState.openWishlistTab(w.id);
      if (sess) {
        router.navigate('search', { id: sess.id });
      }
    } finally {
      busyKeys.delete(key);
    }
  }

  async function runHistoryQuery(query: string): Promise<void> {
    const key = `h:${query}`;
    if (busyKeys.has(key)) return;
    busyKeys.add(key);
    try {
      const sess = await unwrap(startSearch({ body: { query, mode: 'global' } }));
      searchState.upsertSession(sess);
      void searchState.historyRes.refetch();
      router.navigate('search', { id: sess.id });
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to start search');
    } finally {
      busyKeys.delete(key);
    }
  }

  async function removeHistory(query?: string): Promise<void> {
    if (!query) {
      if (clearingHistory) return;
      clearingHistory = true;
      try {
        await searchState.removeHistory();
      } finally {
        clearingHistory = false;
      }
      return;
    }
    const key = `hdel:${query}`;
    if (busyKeys.has(key)) return;
    busyKeys.add(key);
    try {
      await searchState.removeHistory(query);
    } finally {
      busyKeys.delete(key);
    }
  }
</script>

<PageFrame label="Wishlists and search history" onSubmit={addWishlist}>
  {#snippet toolbar()}
    <input
      class="field grow"
      type="text"
      bind:value={newQuery}
      placeholder="Add wishlist search query..."
      aria-label="New wishlist query"
    />
    <label class="checkbox-label">
      <input type="checkbox" bind:checked={autoSearch} />
      Auto-search
    </label>
    <button type="submit" class="btn btn-primary" disabled={!newQuery.trim() || addingWishlist}>
      {#if addingWishlist}
        <span class="spin" aria-hidden="true"><LoaderCircle size={14} /></span>
      {:else}
        <Plus size={14} />
      {/if}
      Add Wishlist
    </button>
  {/snippet}

  <div class="split-grid">
    <section class="panel list-panel" aria-label="Saved wishlists">
      <header class="panel-header">
        <h2>Wishlists ({wishlists.length})</h2>
        {#if scheduleSummary}
          <span class="muted schedule-note tabular-nums">{scheduleSummary}</span>
        {/if}
      </header>
      {#if wishlistsLoading}
        <LoadingState title="Loading wishlists..." compact />
      {:else if searchState.wishlistsRes.error && wishlists.length === 0}
        <EmptyState
          title="Failed to load wishlists"
          hint={searchState.wishlistsRes.error instanceof Error
            ? searchState.wishlistsRes.error.message
            : 'Unable to reach daemon'}
          alert
        >
          <button
            type="button"
            class="btn btn-sm btn-primary"
            onclick={() => void searchState.wishlistsRes.refetch()}
          >
            Retry
          </button>
        </EmptyState>
      {:else if wishlists.length === 0}
        <EmptyState
          title="No saved wishlists yet"
          hint="Add a query above or heart a search tab."
        />
      {:else}
        <ul class="item-list">
          {#each wishlists as w (w.id)}
            <li class="item-row">
              {#if editingWishlistId === w.id}
                <form
                  class="edit-row"
                  onsubmit={(e) => {
                    e.preventDefault();
                    void saveEdit(w);
                  }}
                >
                  <input
                    class="field field-sm grow"
                    type="text"
                    bind:value={editingQuery}
                    aria-label="Edit wishlist query"
                    disabled={busyKeys.has(`edit:${w.id}`)}
                    onkeydown={(e) => {
                      if (e.key === 'Escape') cancelEdit();
                    }}
                  />
                  <label class="checkbox-label">
                    <input type="checkbox" bind:checked={editingAuto} />
                    Auto
                  </label>
                  <button
                    type="submit"
                    class="btn btn-sm btn-primary"
                    disabled={!editingQuery.trim() || busyKeys.has(`edit:${w.id}`)}
                  >
                    Save
                  </button>
                  <button type="button" class="btn btn-sm btn-ghost" onclick={cancelEdit}>
                    Cancel
                  </button>
                </form>
              {:else}
                <div class="item-main">
                  <div class="item-title-line">
                    <strong>{w.query}</strong>
                    {#if w.hit_count > 0}
                      <span
                        class="badge tabular-nums"
                        class:badge-accent={w.preferred_matches > 0}
                        title={w.preferred_matches > 0
                          ? `${w.preferred_matches} preferred match${w.preferred_matches === 1 ? '' : 'es'}`
                          : undefined}
                      >
                        {w.hit_count.toLocaleString()} hit{w.hit_count === 1 ? '' : 's'}
                        {#if w.peer_count > 0}
                          · {w.peer_count} peer{w.peer_count === 1 ? '' : 's'}
                        {/if}
                        {#if w.preferred_matches > 0}
                          · {w.preferred_matches} match
                        {/if}
                      </span>
                    {/if}
                  </div>
                  <span class="muted">
                    Created
                    <time datetime={w.created_at} title={formatFullDateTime(w.created_at)}>
                      {formatDateTime(w.created_at)}
                    </time>
                    {#if w.last_hit_at}
                      · Last hit
                      <time datetime={w.last_hit_at} title={formatFullDateTime(w.last_hit_at)}>
                        {formatDateTime(w.last_hit_at)}
                      </time>
                    {/if}
                  </span>
                </div>
                <div class="item-actions">
                  <button
                    type="button"
                    class="btn btn-sm"
                    class:btn-primary={w.auto_search}
                    disabled={busyKeys.has(`auto:${w.id}`) || busyKeys.has(`del:${w.id}`)}
                    aria-pressed={w.auto_search}
                    onclick={() => toggleAuto(w)}
                  >
                    {w.auto_search ? 'Auto: On' : 'Auto: Off'}
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm btn-icon"
                    title="Edit wishlist query"
                    aria-label="Edit wishlist {w.query}"
                    disabled={busyKeys.has(`del:${w.id}`)}
                    onclick={() => startEdit(w)}
                  >
                    <Pencil size={12} />
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm btn-primary btn-icon"
                    title={w.hit_count > 0 ? 'View results in Search' : 'Search now'}
                    aria-label="Open wishlist {w.query}"
                    disabled={busyKeys.has(`w:${w.id}`) || busyKeys.has(`del:${w.id}`)}
                    onclick={() => openWishlist(w)}
                  >
                    {#if busyKeys.has(`w:${w.id}`)}
                      <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
                    {:else}
                      <Play size={12} />
                    {/if}
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm btn-danger btn-icon"
                    title="Delete wishlist"
                    aria-label="Delete wishlist {w.query}"
                    disabled={busyKeys.has(`del:${w.id}`)}
                    onclick={() => removeWishlist(w.id)}
                  >
                    {#if busyKeys.has(`del:${w.id}`)}
                      <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
                    {:else}
                      <Trash2 size={12} />
                    {/if}
                  </button>
                </div>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </section>

    <section class="panel list-panel" aria-label="Search history">
      <header class="panel-header">
        <h2>Search History ({history.length})</h2>
        {#if history.length > 0}
          <button
            type="button"
            class="btn btn-sm btn-danger"
            disabled={clearingHistory}
            onclick={() => removeHistory()}
          >
            {#if clearingHistory}
              <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
            {/if}
            Clear All
          </button>
        {/if}
      </header>
      {#if historyLoading}
        <LoadingState title="Loading search history..." compact />
      {:else if searchState.historyRes.error && history.length === 0}
        <EmptyState
          title="Failed to load search history"
          hint={searchState.historyRes.error instanceof Error
            ? searchState.historyRes.error.message
            : 'Unable to reach daemon'}
          alert
        >
          <button
            type="button"
            class="btn btn-sm btn-primary"
            onclick={() => void searchState.historyRes.refetch()}
          >
            Retry
          </button>
        </EmptyState>
      {:else if history.length === 0}
        <EmptyState title="No search history yet" />
      {:else}
        <ul class="item-list">
          {#each history as h (h.query)}
            <li class="item-row">
              <div class="item-main">
                <span>{h.query}</span>
                <time
                  class="muted"
                  datetime={h.last_used_at}
                  title={formatFullDateTime(h.last_used_at)}
                >
                  {formatDateTime(h.last_used_at)}
                </time>
              </div>
              <div class="item-actions">
                <button
                  type="button"
                  class="btn btn-sm btn-primary btn-icon"
                  title="Run search"
                  aria-label="Run search for {h.query}"
                  disabled={busyKeys.has(`h:${h.query}`) || busyKeys.has(`hdel:${h.query}`)}
                  onclick={() => runHistoryQuery(h.query)}
                >
                  {#if busyKeys.has(`h:${h.query}`)}
                    <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
                  {:else}
                    <Play size={12} />
                  {/if}
                </button>
                <button
                  type="button"
                  class="btn btn-sm btn-icon"
                  title="Remove entry"
                  aria-label="Remove history entry {h.query}"
                  disabled={busyKeys.has(`hdel:${h.query}`)}
                  onclick={() => removeHistory(h.query)}
                >
                  {#if busyKeys.has(`hdel:${h.query}`)}
                    <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
                  {:else}
                    <Trash2 size={12} />
                  {/if}
                </button>
              </div>
            </li>
          {/each}
        </ul>
      {/if}
    </section>
  </div>
</PageFrame>

<style>
  .checkbox-label {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    color: var(--color-text-muted);
    font-size: 12.5px;
  }

  .split-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.875rem;
    padding: 0.875rem;
    flex: 1;
    min-height: 0;
    overflow: auto;
  }

  .list-panel {
    display: flex;
    flex-direction: column;
    min-height: 0;
  }

  .panel-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    padding: 0.625rem 0.875rem;
    border-bottom: 1px solid var(--color-border);
  }

  .panel-header h2 {
    margin: 0;
    font-size: 13.5px;
    font-weight: 600;
  }

  .schedule-note {
    font-size: 11.5px;
  }

  .item-list {
    list-style: none;
    margin: 0;
    padding: 0;
    overflow-y: auto;
  }

  .item-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.5rem 0.75rem;
    padding: 0.55rem 0.875rem;
    border-bottom: 1px solid var(--color-border);
  }

  .item-main {
    display: flex;
    flex-direction: column;
    min-width: 0;
    flex: 1;
  }

  .item-title-line {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.4rem;
  }

  .item-actions {
    display: inline-flex;
    gap: 0.35rem;
    flex-shrink: 0;
  }

  .edit-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.4rem;
    width: 100%;
  }

  @media (max-width: 820px) {
    .split-grid {
      grid-template-columns: 1fr;
      padding: 0.75rem;
    }
  }
</style>
