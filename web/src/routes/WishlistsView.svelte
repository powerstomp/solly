<script lang="ts">
  import { resource, watch } from 'runed';
  import { LoaderCircle, Play, Plus, Trash2 } from '@lucide/svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import { unwrap } from '$lib/api/client';
  import {
    deleteSearchHistory,
    deleteWishlist,
    listSearchHistory,
    listWishlists,
    startSearch,
    upsertWishlist,
  } from '$lib/api/generated/sdk.gen';
  import type { SearchHistoryDto, WishlistDto } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { useSseEvent } from '$lib/stores/sseHooks';
  import { toasts } from '$lib/stores/toast.svelte';
  import { formatDateTime, formatFullDateTime } from '$lib/utils/format';

  let newQuery = $state('');
  let autoSearch = $state(true);
  let runningQuery = $state('');

  const dataRes = resource(
    () => null,
    async (_v, _prev, { signal }) => {
      const [wRes, hRes] = await Promise.all([
        unwrap(listWishlists({ signal })),
        unwrap(listSearchHistory({ query: { limit: 100 }, signal })),
      ]);
      return {
        wishlists: wRes.items ?? ([] as WishlistDto[]),
        history: hRes.items ?? ([] as SearchHistoryDto[]),
      };
    },
    { once: true },
  );

  let wishlists = $derived(dataRes.current?.wishlists ?? []);
  let history = $derived(dataRes.current?.history ?? []);
  let loading = $derived(dataRes.loading && !dataRes.current);

  watch(
    () => dataRes.error,
    (err) => {
      if (err) {
        toasts.error(err instanceof Error ? err.message : 'Failed to load wishlists');
      }
    },
  );

  useSseEvent('wishlist.updated', () => {
    void dataRes.refetch();
  });

  async function addWishlist(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    const q = newQuery.trim();
    if (!q) return;
    try {
      await unwrap(upsertWishlist({ body: { query: q, auto_search: autoSearch } }));
      newQuery = '';
      await dataRes.refetch();
      toasts.success(`Added wishlist "${q}"`);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to add wishlist');
    }
  }

  async function toggleAuto(w: WishlistDto): Promise<void> {
    try {
      await unwrap(
        upsertWishlist({
          body: {
            id: w.id,
            query: w.query,
            auto_search: !w.auto_search,
            filter_json: w.filter_json,
          },
        }),
      );
      await dataRes.refetch();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to update wishlist');
    }
  }

  async function removeWishlist(id: string): Promise<void> {
    try {
      await unwrap(deleteWishlist({ path: { id } }));
      dataRes.mutate({
        wishlists: wishlists.filter((w) => w.id !== id),
        history,
      });
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to delete wishlist');
    }
  }

  async function runQuery(query: string): Promise<void> {
    if (runningQuery) return;
    runningQuery = query;
    try {
      const sess = await unwrap(startSearch({ body: { query, mode: 'global' } }));
      router.navigate('search', { id: sess.id });
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to start search');
    } finally {
      runningQuery = '';
    }
  }

  async function removeHistory(query?: string): Promise<void> {
    try {
      await unwrap(deleteSearchHistory(query ? { query: { query } } : undefined));
      await dataRes.refetch();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to delete history');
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
    <button type="submit" class="btn btn-primary" disabled={!newQuery.trim()}>
      <Plus size={14} />
      Add Wishlist
    </button>
  {/snippet}

  <div class="split-grid">
    <section class="panel list-panel" aria-label="Saved wishlists">
      <header class="panel-header">
        <h2>Wishlists ({wishlists.length})</h2>
      </header>
      {#if loading}
        <LoadingState title="Loading wishlists..." compact />
      {:else}
        <ul class="item-list">
          {#if wishlists.length === 0}
            <li class="empty">
              No saved wishlists yet. Add a query above or save one from Search.
            </li>
          {:else}
            {#each wishlists as w (w.id)}
              <li class="item-row">
                <div class="item-main">
                  <strong>{w.query}</strong>
                  <span class="muted">
                    Created
                    <time datetime={w.created_at} title={formatFullDateTime(w.created_at)}>
                      {formatDateTime(w.created_at)}
                    </time>
                  </span>
                </div>
                <div class="item-actions">
                  <button
                    type="button"
                    class="btn btn-sm"
                    class:btn-primary={w.auto_search}
                    aria-pressed={w.auto_search}
                    onclick={() => toggleAuto(w)}
                  >
                    {w.auto_search ? 'Auto: On' : 'Auto: Off'}
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm btn-primary btn-icon"
                    title="Search now"
                    aria-label="Search {w.query} now"
                    disabled={runningQuery === w.query}
                    onclick={() => runQuery(w.query)}
                  >
                    {#if runningQuery === w.query}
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
                    onclick={() => removeWishlist(w.id)}
                  >
                    <Trash2 size={12} />
                  </button>
                </div>
              </li>
            {/each}
          {/if}
        </ul>
      {/if}
    </section>

    <section class="panel list-panel" aria-label="Search history">
      <header class="panel-header">
        <h2>Search History ({history.length})</h2>
        {#if history.length > 0}
          <button type="button" class="btn btn-sm btn-danger" onclick={() => removeHistory()}>
            Clear All
          </button>
        {/if}
      </header>
      {#if loading}
        <LoadingState title="Loading search history..." compact />
      {:else}
        <ul class="item-list">
          {#if history.length === 0}
            <li class="empty">No search history yet</li>
          {:else}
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
                    disabled={runningQuery === h.query}
                    onclick={() => runQuery(h.query)}
                  >
                    {#if runningQuery === h.query}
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
                    onclick={() => removeHistory(h.query)}
                  >
                    <Trash2 size={12} />
                  </button>
                </div>
              </li>
            {/each}
          {/if}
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
    padding: 0.625rem 0.875rem;
    border-bottom: 1px solid var(--color-border);
  }

  .panel-header h2 {
    margin: 0;
    font-size: 13.5px;
    font-weight: 600;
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

  .item-actions {
    display: inline-flex;
    gap: 0.35rem;
    flex-shrink: 0;
  }

  .empty {
    color: var(--color-text-dim);
    font-size: 12px;
    padding: 1.5rem;
    text-align: center;
  }

  @media (max-width: 820px) {
    .split-grid {
      grid-template-columns: 1fr;
      padding: 0.75rem;
    }
  }
</style>
