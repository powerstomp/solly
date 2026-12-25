<script lang="ts">
  import { onDestroy, tick } from 'svelte';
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
    snapshotWishlistIds: ReadonlySet<string>;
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
    onEditQuery: (sess: SearchSessionDto, nextQuery: string) => Promise<void>;
  }

  let {
    showHistory,
    historyItems,
    historyTotal,
    sessions,
    snapshotWishlistIds,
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
    onEditQuery,
  }: Props = $props();

  let editingId = $state('');
  let editDraft = $state('');
  let editBusy = $state(false);
  let editInputEl = $state<HTMLInputElement | undefined>();

  const HOLD_EDIT_MS = 450;
  let holdTimer: ReturnType<typeof setTimeout> | null = null;
  let holdStartX = 0;
  let holdStartY = 0;
  let suppressNextClickId = '';

  function clearHold(): void {
    if (holdTimer !== null) {
      clearTimeout(holdTimer);
      holdTimer = null;
    }
  }

  onDestroy(clearHold);

  function startHold(event: PointerEvent, sess: SearchSessionDto): void {
    if (event.button !== 0 || editBusy || closingIds?.has(sess.id)) return;
    clearHold();
    holdStartX = event.clientX;
    holdStartY = event.clientY;
    holdTimer = setTimeout(() => {
      holdTimer = null;
      suppressNextClickId = sess.id;
      onSelectTab(sess.id);
      void beginEdit(sess);
    }, HOLD_EDIT_MS);
  }

  function moveHold(event: PointerEvent): void {
    if (holdTimer === null) return;
    if (Math.hypot(event.clientX - holdStartX, event.clientY - holdStartY) > 6) {
      clearHold();
    }
  }

  // Find boundary between non-wishlist and wishlist groups from the frozen snapshot.
  let wishlistSplitIdx = $derived.by(() => {
    const firstWish = sessions.findIndex((s) => snapshotWishlistIds.has(s.id));
    if (firstWish <= 0) return -1;
    // Only draw the divider if everything before it is non-wishlist.
    return sessions.slice(0, firstWish).every((s) => !snapshotWishlistIds.has(s.id))
      ? firstWish
      : -1;
  });

  async function beginEdit(sess: SearchSessionDto): Promise<void> {
    if (editBusy || closingIds?.has(sess.id)) return;
    editingId = sess.id;
    editDraft = sess.query;
    await tick();
    editInputEl?.focus();
    editInputEl?.select();
  }

  function cancelEdit(): void {
    if (editBusy) return;
    editingId = '';
    editDraft = '';
  }

  async function commitEdit(sess: SearchSessionDto): Promise<void> {
    const trimmed = editDraft.trim();
    if (!trimmed || trimmed === sess.query) {
      cancelEdit();
      return;
    }
    editBusy = true;
    try {
      await onEditQuery(sess, trimmed);
      editingId = '';
      editDraft = '';
    } finally {
      editBusy = false;
    }
  }

  function handleTabKeyDown(event: KeyboardEvent): void {
    if (editingId) return;
    if (sessions.length < 2) return;
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
    event.preventDefault();
    const cur = sessions.findIndex((s) => s.id === activeId);
    const delta = event.key === 'ArrowRight' ? 1 : -1;
    const nextIdx = (Math.max(0, cur) + delta + sessions.length) % sessions.length;
    onSelectTab(sessions[nextIdx]!.id);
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
  {@const editing = editingId === sess.id}
  <div
    class="tab-item"
    role="presentation"
    class:selected
    class:wishlist-tab={wishlistTab}
    class:has-unseen={unseen > 0}
    class:preferred-alert={prefAlert}
    class:is-closing={closing}
  >
    {#if editing}
      <form
        class="tab-edit-form"
        onsubmit={(e) => {
          e.preventDefault();
          void commitEdit(sess);
        }}
      >
        <input
          bind:this={editInputEl}
          class="tab-edit-input"
          type="text"
          bind:value={editDraft}
          disabled={editBusy}
          aria-label="Edit search query"
          onkeydown={(e) => {
            if (e.key === 'Escape') {
              e.stopPropagation();
              cancelEdit();
            }
          }}
          onblur={() => cancelEdit()}
        />
        {#if editBusy}
          <span class="spin tab-edit-spin" aria-hidden="true"><LoaderCircle size={12} /></span>
        {/if}
      </form>
    {:else}
      <button
        type="button"
        class="tab-heart"
        class:saved
        disabled={closing || heartBusy}
        title={saved ? 'Remove from wishlists' : 'Save query as auto-searching wishlist'}
        aria-label={saved
          ? `Remove ${sess.query} from wishlists`
          : `Save ${sess.query} to wishlists`}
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
        onpointerdown={(e) => startHold(e, sess)}
        onpointermove={moveHold}
        onpointerup={clearHold}
        onpointercancel={clearHold}
        onpointerleave={clearHold}
        onclick={() => {
          if (suppressNextClickId === sess.id) {
            suppressNextClickId = '';
            return;
          }
          onSelectTab(sess.id);
        }}
        ondblclick={() => {
          if (selected) void beginEdit(sess);
        }}
      >
        {#if !sess.idle}
          <span class="pulse-dot tab-live-dot" title="Receiving peer results">
            <span class="sr-only">Receiving peer results</span>
          </span>
        {/if}
        <span
          class="tab-query"
          title={`${
            wishlistTab
              ? 'Wishlist: '
              : sess.mode === 'room' && sess.room
                ? `Room #${sess.room}: `
                : sess.mode === 'user' && sess.username
                  ? `User ${sess.username}: `
                  : ''
          }${sess.query} (hold or double-click to edit)`}
        >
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
    {/if}
  </div>
{/snippet}

{#if sessions.length > 0}
  <div class="tab-bar">
    <div
      class="tab-strip"
      role="tablist"
      aria-label="Search sessions"
      tabindex={-1}
      onkeydown={handleTabKeyDown}
    >
      {#each sessions as sess, idx (sess.id)}
        {#if idx === wishlistSplitIdx}
          <span class="tab-group-sep" aria-hidden="true"></span>
        {/if}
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
    margin: 0 0.25rem;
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

  .tab-edit-form {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    padding: 0.2rem 0.45rem;
    min-height: 2rem;
  }

  .tab-edit-input {
    width: 12rem;
    max-width: 45vw;
    border: 1px solid var(--color-accent);
    border-radius: var(--radius-xs);
    background-color: var(--color-bg);
    color: var(--color-text);
    font-size: 12.5px;
    padding: 0.14rem 0.4rem;
    outline: none;
  }

  .tab-edit-spin {
    color: var(--color-text-muted);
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
    opacity: 0;
    transition:
      color var(--dur-fast) var(--ease-out),
      opacity var(--dur-fast) var(--ease-out);
  }

  .tab-item:hover .tab-heart,
  .tab-item:focus-within .tab-heart,
  .tab-item.selected .tab-heart,
  .tab-heart.saved {
    opacity: 1;
  }

  .tab-heart:hover,
  .tab-heart.saved {
    color: var(--color-accent);
  }

  .tab-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    min-height: 2rem;
    padding: 0.32rem 0.35rem 0.32rem 0.2rem;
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
