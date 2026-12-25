<script module lang="ts">
  import type { Snippet } from 'svelte';

  export interface TableColumn<Row> {
    key: string;
    label: string;
    sortKey?: string;
    align?: 'left' | 'right';
    width?: string;
    cell: Snippet<[Row]>;
  }
</script>

<script lang="ts" generics="T">
  import { ScrollState } from 'runed';
  import ArrowDown from '@lucide/svelte/icons/arrow-down';
  import ArrowUp from '@lucide/svelte/icons/arrow-up';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import { layout } from '$lib/stores/layout.svelte';
  import { createScrollMemory } from '$lib/stores/viewState.svelte';

  interface Props {
    rows: T[];
    rowKey: (row: T, index: number) => string;
    columns: Array<TableColumn<T>>;
    sortBy?: string;
    sortDir?: 'asc' | 'desc';
    onSort?: (sortKey: string) => void;
    onRowDoubleClick?: (row: T) => void;
    rowClass?: (row: T) => string;
    mobileCard?: Snippet<[T]>;
    emptyText?: string;
    loading?: boolean;
    loadingText?: string;
    scrollKey?: string;
    onScrollTopChange?: (atTop: boolean) => void;
  }

  let {
    rows,
    rowKey,
    columns,
    sortBy = '',
    sortDir = 'asc',
    onSort,
    onRowDoubleClick,
    rowClass,
    mobileCard,
    emptyText = 'No items',
    loading = false,
    loadingText = 'Loading...',
    scrollKey = '',
    onScrollTopChange,
  }: Props = $props();

  let wrapEl = $state<HTMLDivElement | null>(null);
  const scrollMem = createScrollMemory((top) => onScrollTopChange?.(top <= 4));

  const scroll = new ScrollState({
    element: () => wrapEl,
    offset: { top: 4 },
    onScroll: () => {
      scrollMem.save(scrollKey, wrapEl);
      onScrollTopChange?.(scroll.arrived.top);
    },
  });

  $effect(() => {
    scrollMem.sync(wrapEl, scrollKey, rows.length > 0);
  });
</script>

<div class="table-shell">
  {#if loading && rows.length > 0}
    <div class="loading-bar" aria-hidden="true"></div>
  {/if}
  <div class="table-wrap" bind:this={wrapEl}>
    {#if layout.isMobile && mobileCard}
      {#if rows.length === 0}
        <div class="empty-cell">
          {#if loading}
            <span class="empty-loading">
              <span class="spin" aria-hidden="true"><LoaderCircle size={15} /></span>
              <span>{loadingText}</span>
            </span>
          {:else}
            {emptyText}
          {/if}
        </div>
      {:else}
        <div class="mobile-cards">
          {#each rows as row, index (rowKey(row, index))}
            <div class="mobile-card panel {rowClass?.(row) ?? ''}">
              {@render mobileCard(row)}
            </div>
          {/each}
        </div>
      {/if}
    {:else}
      <table class="data-table">
        <thead>
          <tr>
            {#each columns as col (col.key)}
              {@const sorted = Boolean(col.sortKey && sortBy === col.sortKey)}
              <th
                scope="col"
                class:align-right={col.align === 'right'}
                style:width={col.width}
                aria-sort={sorted ? (sortDir === 'asc' ? 'ascending' : 'descending') : undefined}
              >
                {#if col.sortKey && onSort}
                  <button type="button" class="sort-btn" onclick={() => onSort(col.sortKey!)}>
                    <span>{col.label}</span>
                    {#if sorted}
                      {#if sortDir === 'asc'}
                        <ArrowUp size={12} />
                      {:else}
                        <ArrowDown size={12} />
                      {/if}
                    {/if}
                  </button>
                {:else}
                  <span>{col.label}</span>
                {/if}
              </th>
            {/each}
          </tr>
        </thead>
        <tbody>
          {#if rows.length === 0}
            <tr>
              <td class="empty-cell" colspan={columns.length}>
                {#if loading}
                  <span class="empty-loading">
                    <span class="spin" aria-hidden="true"><LoaderCircle size={15} /></span>
                    <span>{loadingText}</span>
                  </span>
                {:else}
                  {emptyText}
                {/if}
              </td>
            </tr>
          {:else}
            {#each rows as row, index (rowKey(row, index))}
              <tr class={rowClass?.(row) ?? ''} ondblclick={() => onRowDoubleClick?.(row)}>
                {#each columns as col (col.key)}
                  <td class:align-right={col.align === 'right'}>
                    {@render col.cell(row)}
                  </td>
                {/each}
              </tr>
            {/each}
          {/if}
        </tbody>
      </table>
    {/if}
  </div>
</div>

<style>
  .table-shell {
    position: relative;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  .table-wrap {
    width: 100%;
    overflow: auto;
    flex: 1;
  }

  .data-table {
    width: 100%;
    border-collapse: collapse;
    table-layout: fixed;
    font-size: 12.5px;
  }

  th {
    position: sticky;
    top: 0;
    z-index: 2;
    background-color: var(--color-surface);
    border-bottom: 1px solid var(--color-border-strong);
    padding: 0.45rem 0.625rem;
    text-align: left;
    font-size: 11.5px;
    font-weight: 600;
    color: var(--color-text-muted);
    white-space: nowrap;
  }

  td {
    border-bottom: 1px solid var(--color-border);
    padding: 0.38rem 0.625rem;
    vertical-align: middle;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  tbody tr {
    transition: background-color var(--dur-fast) var(--ease-out);
  }

  tbody tr:hover {
    background-color: var(--color-surface-hover);
  }

  .align-right {
    text-align: right;
  }

  .sort-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    border: none;
    background: transparent;
    padding: 0;
    color: inherit;
    font-weight: inherit;
  }

  .sort-btn:hover {
    color: var(--color-text);
  }

  .empty-cell {
    text-align: center;
    padding: 2.5rem 1rem;
    color: var(--color-text-dim);
  }

  .empty-loading {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
    color: var(--color-text-muted);
  }

  .mobile-cards {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    padding: 0.625rem 0.75rem;
  }

  .mobile-card {
    padding: 0.65rem 0.75rem;
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
  }
</style>
