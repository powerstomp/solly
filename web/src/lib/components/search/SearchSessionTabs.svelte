<script lang="ts">
  import { cubicOut } from 'svelte/easing';
  import { slide } from 'svelte/transition';
  import Heart from '@lucide/svelte/icons/heart';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import X from '@lucide/svelte/icons/x';
  import type { SearchHistoryDto, SearchSessionDto } from '$lib/api/generated/types.gen';
  import { isWishlistSession } from '$lib/stores/searchState.svelte';

  interface Props {
    showHistory: boolean;
    historyItems: SearchHistoryDto[];
    historyTotal: number;
    sessions: SearchSessionDto[];
    activeId: string;
    closingIds?: ReadonlySet<string>;
    wishlistBusyIds?: ReadonlySet<string>;
    isWishlisted: (query: string) => boolean;
    unseenHits: (sess: SearchSessionDto) => number;
    hasPreferredAlert: (sess: SearchSessionDto) => boolean;
    onPickHistory: (query: string) => void;
    onOpenAllHistory: () => void;
    onSelectTab: (id: string) => void;
    onCloseTab: (id: string) => void;
    onToggleWishlist: (sess: SearchSessionDto) => void;
  }

  let {
    showHistory,
    historyItems,
    historyTotal,
    sessions,
    activeId,
    closingIds,
    wishlistBusyIds,
    isWishlisted,
    unseenHits,
    hasPreferredAlert,
    onPickHistory,
    onOpenAllHistory,
    onSelectTab,
    onCloseTab,
    onToggleWishlist,
  }: Props = $props();

  let manualSessions = $derived(sessions.filter((s) => !isWishlistSession(s)));
  let wishlistSessions = $derived(sessions.filter((s) => isWishlistSession(s)));
  let orderedSessions = $derived([...manualSessions, ...wishlistSessions]);

  function handleTabKeyDown(event: KeyboardEvent): void {
    if (orderedSessions.length < 2) return;
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
    event.preventDefault();
    const cur = orderedSessions.findIndex((s) => s.id === activeId);
    const delta = event.key === 'ArrowRight' ? 1 : -1;
    const nextIdx = (Math.max(0, cur) + delta + orderedSessions.length) % orderedSessions.length;
    onSelectTab(orderedSessions[nextIdx]!.id);
  }
</script>

{#if showHistory}
  <div class="history-bar" transition:slide={{ duration: 150, easing: cubicOut }}>
    <span class="history-label">Recent:</span>
    {#if historyItems.length === 0}
      <span class="history-empty">No recent searches</span>
    {:else}
      {#each historyItems as item (item.query)}
        <button type="button" class="btn btn-sm" onclick={() => onPickHistory(item.query)}>
          {item.query}
        </button>
      {/each}
      {#if historyTotal > historyItems.length}
        <button type="button" class="btn btn-sm btn-ghost history-more" onclick={onOpenAllHistory}>
          All {historyTotal}…
        </button>
      {/if}
    {/if}
  </div>
{/if}

{#snippet tabChip(sess: SearchSessionDto)}
  {@const selected = sess.id === activeId}
  {@const wishlistTab = isWishlistSession(sess)}
  {@const saved = wishlistTab || isWishlisted(sess.query)}
  {@const unseen = selected ? 0 : unseenHits(sess)}
  {@const prefAlert = !selected && hasPreferredAlert(sess)}
  {@const closing = closingIds?.has(sess.id) ?? false}
  {@const heartBusy = wishlistBusyIds?.has(sess.id) ?? false}
  <div
    class="tab-item"
    class:selected
    class:wishlist-tab={wishlistTab}
    class:has-unseen={unseen > 0}
    class:preferred-alert={prefAlert}
    class:is-closing={closing}
  >
    <button
      type="button"
      class="tab-heart"
      class:saved
      disabled={closing || heartBusy}
      title={saved ? 'Remove from wishlists' : 'Save query as auto-searching wishlist'}
      aria-label={saved ? `Remove ${sess.query} from wishlists` : `Save ${sess.query} to wishlists`}
      aria-pressed={saved}
      onclick={() => onToggleWishlist(sess)}
    >
      {#if heartBusy}
        <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
      {:else}
        <Heart size={12} fill={saved ? 'currentColor' : 'none'} />
      {/if}
    </button>
    <button
      type="button"
      role="tab"
      class="tab-btn"
      aria-selected={selected}
      onclick={() => onSelectTab(sess.id)}
    >
      {#if !sess.idle}
        <span class="pulse-dot tab-live-dot" title="Receiving peer results">
          <span class="sr-only">Receiving peer results</span>
        </span>
      {/if}
      <span class="tab-query" title={wishlistTab ? `Wishlist: ${sess.query}` : sess.query}>
        {sess.query}
      </span>
      <span
        class="badge tabular-nums"
        class:badge-accent={unseen > 0}
        title={unseen > 0 ? `${unseen} unseen hit${unseen === 1 ? '' : 's'}` : undefined}
      >
        {sess.hit_count.toLocaleString()}
      </span>
    </button>
    <button
      type="button"
      class="tab-close"
      disabled={closing}
      title={wishlistTab ? 'Clear wishlist results and close tab' : `Close search ${sess.query}`}
      aria-label={wishlistTab
        ? `Clear results for wishlist ${sess.query}`
        : `Close search ${sess.query}`}
      onclick={() => onCloseTab(sess.id)}
    >
      {#if closing}
        <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
      {:else}
        <X size={12} />
      {/if}
    </button>
  </div>
{/snippet}

{#if orderedSessions.length > 0}
  <div class="tab-bar">
    <div
      class="tab-strip"
      role="tablist"
      aria-label="Search sessions"
      tabindex={-1}
      onkeydown={handleTabKeyDown}
    >
      {#each manualSessions as sess (sess.id)}
        {@render tabChip(sess)}
      {/each}

      {#if manualSessions.length > 0 && wishlistSessions.length > 0}
        <span class="tab-group-sep" aria-hidden="true"></span>
      {/if}

      {#each wishlistSessions as sess (sess.id)}
        {@render tabChip(sess)}
      {/each}
    </div>
  </div>
{/if}

<style>
  .tab-live-dot {
    color: var(--color-ok);
  }

  .history-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.375rem;
    padding: 0.5rem 0.875rem;
    max-height: 9rem;
    overflow-y: auto;
    background-color: var(--color-surface-elevated);
    border-bottom: 1px solid var(--color-border);
  }

  .history-label,
  .history-empty {
    color: var(--color-text-muted);
    font-size: 12px;
  }

  .history-more {
    color: var(--color-accent);
  }

  .tab-bar {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    padding: 0.32rem 0.875rem 0 0.75rem;
    border-bottom: 1px solid var(--color-border);
    background-color: var(--color-bg);
  }

  .tab-strip {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 0.25rem;
    overflow-x: auto;
  }

  .tab-group-sep {
    width: 1px;
    height: 1.25rem;
    margin: 0 0.2rem;
    background-color: var(--color-border-strong);
    flex-shrink: 0;
  }

  .tab-item {
    display: inline-flex;
    align-items: center;
    border: 1px solid transparent;
    border-top-width: 2px;
    border-bottom: none;
    border-radius: var(--radius-sm) var(--radius-sm) 0 0;
    background-color: var(--color-surface);
    flex-shrink: 0;
    transition:
      background-color var(--dur-fast) var(--ease-out),
      border-color var(--dur-fast) var(--ease-out),
      box-shadow var(--dur-fast) var(--ease-out);
  }

  .tab-item.wishlist-tab {
    background-color: color-mix(in srgb, var(--color-accent) 6%, var(--color-surface));
  }

  .tab-item.has-unseen:not(.selected) {
    border-color: var(--color-accent-border);
  }

  .tab-item.preferred-alert:not(.selected) {
    border-color: var(--color-accent-border-strong);
    box-shadow: inset 2px 0 0 var(--color-accent);
    background-color: var(--color-accent-soft);
  }

  .tab-item.wishlist-tab.preferred-alert:not(.selected) {
    background-color: color-mix(in srgb, var(--color-accent) 16%, var(--color-surface));
  }

  .tab-item.is-closing {
    opacity: 0.55;
  }

  .tab-item.selected {
    border-color: var(--color-border-strong);
    border-top-color: var(--color-accent);
    background-color: var(--color-surface-elevated);
  }

  .tab-item.wishlist-tab.selected {
    background-color: color-mix(in srgb, var(--color-accent) 6%, var(--color-surface-elevated));
  }

  .tab-heart {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 1.55rem;
    min-height: 1.75rem;
    padding: 0.2rem 0.15rem 0.2rem 0.4rem;
    border: none;
    background: transparent;
    color: var(--color-text-dim);
    opacity: 0.65;
    transition:
      color var(--dur-fast) var(--ease-out),
      opacity var(--dur-fast) var(--ease-out);
  }

  .tab-item:hover .tab-heart,
  .tab-item.selected .tab-heart,
  .tab-heart.saved {
    opacity: 1;
  }

  .tab-heart:hover {
    color: var(--color-accent);
  }

  .tab-heart.saved {
    color: var(--color-accent);
  }

  .tab-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    min-height: 2rem;
    padding: 0.32rem 0.4rem 0.32rem 0.2rem;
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
    align-items: center;
    justify-content: center;
    min-width: 1.65rem;
    min-height: 1.75rem;
    padding: 0.2rem;
    border: none;
    border-radius: var(--radius-xs);
    background: transparent;
    color: var(--color-text-dim);
  }

  .tab-close:hover {
    color: var(--color-text);
  }
</style>
