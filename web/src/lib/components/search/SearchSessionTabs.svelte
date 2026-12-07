<script lang="ts">
  import { Heart, X } from '@lucide/svelte';
  import type { SearchHistoryDto, SearchSessionDto } from '$lib/api/generated/types.gen';

  interface Props {
    showHistory: boolean;
    historyItems: SearchHistoryDto[];
    sessions: SearchSessionDto[];
    activeId: string;
    hasActiveSession: boolean;
    onPickHistory: (query: string) => void;
    onSelectTab: (id: string) => void;
    onCloseTab: (id: string) => void;
    onSaveWishlist: () => void;
  }

  let {
    showHistory,
    historyItems,
    sessions,
    activeId,
    hasActiveSession,
    onPickHistory,
    onSelectTab,
    onCloseTab,
    onSaveWishlist,
  }: Props = $props();
</script>

{#if showHistory}
  <div class="history-bar">
    <span class="history-label">Recent:</span>
    {#if historyItems.length === 0}
      <span class="history-empty">No recent searches</span>
    {:else}
      {#each historyItems as item (item.query)}
        <button type="button" class="btn btn-sm" onclick={() => onPickHistory(item.query)}>
          {item.query}
        </button>
      {/each}
    {/if}
  </div>
{/if}

{#if sessions.length > 0}
  <div class="tab-bar">
    <div class="tab-strip" role="tablist" aria-label="Search sessions">
      {#each sessions as sess (sess.id)}
        {@const selected = sess.id === activeId}
        <div class="tab-item" class:selected>
          <button
            type="button"
            role="tab"
            class="tab-btn"
            aria-selected={selected}
            onclick={() => onSelectTab(sess.id)}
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
            onclick={() => onCloseTab(sess.id)}
          >
            <X size={12} />
          </button>
        </div>
      {/each}
    </div>
    {#if hasActiveSession}
      <button
        type="button"
        class="btn btn-sm btn-ghost tab-wishlist-btn"
        onclick={onSaveWishlist}
        title="Save active query as an auto-searching wishlist"
      >
        <Heart size={12} />
        Save Wishlist
      </button>
    {/if}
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
    background-color: var(--color-surface-elevated);
    border-bottom: 1px solid var(--color-border);
  }

  .history-label,
  .history-empty {
    color: var(--color-text-muted);
    font-size: 12px;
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

  .tab-wishlist-btn {
    flex-shrink: 0;
    margin-bottom: 0.25rem;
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
    padding: 0.32rem 0.55rem;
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
</style>
