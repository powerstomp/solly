<script lang="ts">
  import { FOLDER_CHILD_STEP, treeRowKey, type BrowseTreeRow } from '$lib/stores/browseTree';

  interface Props {
    currentPath: string;
    hasExpanded: boolean;
    showFilter: boolean;
    folderFilterInput: string;
    folderFilterActive: boolean;
    loadingRoot: boolean;
    treeRows: BrowseTreeRow[];
    downloadingFolder: string;
    onEnterFolder: (path: string) => void;
    onCollapseTree: () => void;
    onFolderFilterChange: (value: string) => void;
    onTreeClick: (event: MouseEvent) => void;
  }

  let {
    currentPath,
    hasExpanded,
    showFilter,
    folderFilterInput,
    folderFilterActive,
    loadingRoot,
    treeRows,
    downloadingFolder,
    onEnterFolder,
    onCollapseTree,
    onFolderFilterChange,
    onTreeClick,
  }: Props = $props();
</script>

<aside class="folders-pane" aria-label="Folder directory tree">
  <div class="pane-head">
    <div class="pane-title-row">
      <span class="pane-title">Folders</span>
      <div class="pane-actions">
        {#if currentPath}
          <button
            type="button"
            class="mini-link"
            onclick={() => onEnterFolder('')}
            title="Jump to root"
          >
            Root
          </button>
        {/if}
        {#if hasExpanded}
          <button
            type="button"
            class="mini-link"
            onclick={onCollapseTree}
            title="Collapse all folders"
          >
            Collapse
          </button>
        {/if}
      </div>
    </div>
    {#if showFilter}
      <input
        class="field field-sm"
        type="search"
        value={folderFilterInput}
        oninput={(e) => onFolderFilterChange(e.currentTarget.value)}
        placeholder="Filter loaded folders..."
        aria-label="Filter loaded folders"
      />
    {/if}
  </div>

  {#if loadingRoot && treeRows.length === 0}
    <p class="muted pad">Loading directory tree...</p>
  {:else if treeRows.length === 0}
    <p class="muted pad">
      {folderFilterActive ? 'No matching loaded folders' : 'No shared folders'}
    </p>
  {:else}
    <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
    <ul class="folder-list" aria-label="Shared directories" onclick={onTreeClick}>
      {#each treeRows as row (treeRowKey(row))}
        {#if row.kind === 'more'}
          <li class="tree-row tree-more-row" style:padding-left="{0.5 + row.depth * 0.9}rem">
            <button type="button" class="more-btn" data-action="more" data-parent={row.parentPath}>
              +{Math.min(FOLDER_CHILD_STEP, row.remaining).toLocaleString()} more ({row.remaining.toLocaleString()}
              left)
            </button>
            {#if row.remaining > FOLDER_CHILD_STEP}
              <button
                type="button"
                class="mini-link"
                data-action="more-all"
                data-parent={row.parentPath}
                data-total={row.total}
              >
                Show all
              </button>
            {/if}
          </li>
        {:else}
          {@const selected = currentPath === row.path}
          <li
            class="tree-row"
            class:selected
            class:leaf={row.hasChildren === false}
            data-path={row.path}
            style:padding-left="{0.35 +
              row.depth * 0.9 +
              (row.hasChildren === false ? 1.25 : 0)}rem"
          >
            {#if row.loading}
              <span class="tree-chevron ico ico-loader spin" aria-hidden="true"></span>
            {:else if row.hasChildren !== false}
              <button
                type="button"
                class="tree-chevron ico ico-chev"
                class:expanded={row.expanded}
                data-action="toggle"
                aria-expanded={row.expanded}
                aria-label={row.expanded ? `Collapse ${row.name}` : `Expand ${row.name}`}
              ></button>
            {/if}

            <button
              type="button"
              class="folder-btn"
              class:open={row.expanded || selected}
              data-action="select"
              aria-current={selected ? 'location' : undefined}
              title={row.path}
            >
              {row.name}
            </button>

            <button
              type="button"
              class="tree-dl-btn ico ico-dl"
              class:busy={downloadingFolder === row.path}
              class:spin={downloadingFolder === row.path}
              data-action="download"
              title="Download folder"
              aria-label="Download {row.name}"
              disabled={downloadingFolder === row.path}
            ></button>
          </li>
        {/if}
      {/each}
    </ul>
  {/if}
</aside>

<style>
  .folders-pane {
    display: flex;
    flex-direction: column;
    flex: 1;
    background-color: var(--color-surface);
    min-width: 0;
    min-height: 0;
  }

  .pane-head {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
    padding: 0.5rem 0.75rem;
    border-bottom: 1px solid var(--color-border);
  }

  .pane-title-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }

  .pane-title {
    font-size: 12px;
    font-weight: 600;
    color: var(--color-text-muted);
  }

  .pane-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
  }

  .mini-link {
    border: none;
    background: transparent;
    padding: 0;
    font-size: 11.5px;
    color: var(--color-accent);
    flex-shrink: 0;
  }

  .mini-link:hover {
    text-decoration: underline;
  }

  .folder-list {
    display: block;
    list-style: none;
    margin: 0;
    padding: 0.3rem;
    overflow-y: auto;
    flex: 1;
  }

  .tree-row {
    display: flex;
    align-items: center;
    gap: 0.15rem;
    height: 26px;
    margin-bottom: 1px;
    border-radius: var(--radius-xs);
    padding-right: 0.2rem;
    min-width: 0;
    contain: strict;
    transition: background-color var(--dur-fast) var(--ease-out);
  }

  .tree-row:hover {
    background-color: var(--color-surface-hover);
  }

  .tree-row.selected {
    background-color: var(--color-accent-soft);
  }

  .tree-row.selected .folder-btn {
    color: var(--color-text);
    font-weight: 600;
  }

  .tree-more-row {
    justify-content: space-between;
    padding-right: 0.4rem;
  }

  .tree-more-row:hover {
    background-color: transparent;
  }

  .more-btn {
    border: none;
    background: transparent;
    padding: 0.15rem 0.3rem;
    font-size: 12px;
    color: var(--color-accent);
    text-align: left;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .more-btn:hover {
    text-decoration: underline;
  }

  /* CSS mask icons render zero <svg> or <use> DOM nodes per tree row */
  .ico::before,
  .folder-btn::before {
    content: '';
    display: block;
    width: 13px;
    height: 13px;
    background-color: currentColor;
    -webkit-mask-repeat: no-repeat;
    mask-repeat: no-repeat;
    -webkit-mask-position: center;
    mask-position: center;
    -webkit-mask-size: contain;
    mask-size: contain;
  }

  .ico-chev::before {
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='m9 18 6-6-6-6'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='m9 18 6-6-6-6'/%3E%3C/svg%3E");
  }

  .ico-chev.expanded::before {
    transform: rotate(90deg);
  }

  .ico-loader::before {
    width: 12px;
    height: 12px;
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M21 12a9 9 0 1 1-6.219-8.56'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M21 12a9 9 0 1 1-6.219-8.56'/%3E%3C/svg%3E");
  }

  .ico-dl::before {
    width: 12px;
    height: 12px;
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z'/%3E%3Cpath d='M12 10v6'/%3E%3Cpath d='m15 13-3 3-3-3'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z'/%3E%3Cpath d='M12 10v6'/%3E%3Cpath d='m15 13-3 3-3-3'/%3E%3C/svg%3E");
  }

  .ico-dl.busy::before {
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M21 12a9 9 0 1 1-6.219-8.56'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M21 12a9 9 0 1 1-6.219-8.56'/%3E%3C/svg%3E");
  }

  .tree-chevron {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 1.25rem;
    height: 1.25rem;
    flex-shrink: 0;
    border: none;
    border-radius: var(--radius-xs);
    background: transparent;
    padding: 0;
    color: var(--color-text-muted);
  }

  .tree-chevron:hover {
    color: var(--color-text);
    background-color: var(--color-surface-elevated);
  }

  .folder-btn {
    position: relative;
    flex: 1;
    display: block;
    padding: 0 0.3rem 0 1.45rem;
    height: 24px;
    line-height: 24px;
    border: none;
    background: transparent;
    text-align: left;
    min-width: 0;
    font-size: 12.5px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .folder-btn::before {
    position: absolute;
    left: 0.25rem;
    top: 50%;
    transform: translateY(-50%);
    width: 14px;
    height: 14px;
    color: var(--color-accent);
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z'/%3E%3C/svg%3E");
  }

  .folder-btn.open::before {
    -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2'/%3E%3C/svg%3E");
    mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%23000' stroke-width='2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2'/%3E%3C/svg%3E");
  }

  .tree-dl-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 1.35rem;
    height: 1.25rem;
    padding: 0;
    border: none;
    border-radius: var(--radius-xs);
    background: transparent;
    color: var(--color-text-muted);
    opacity: 0.25;
    flex-shrink: 0;
  }

  .tree-dl-btn:hover:not(:disabled) {
    background-color: var(--color-surface-elevated);
    color: var(--color-accent);
  }

  .tree-row:hover .tree-dl-btn,
  .tree-row:focus-within .tree-dl-btn,
  .tree-dl-btn:focus-visible {
    opacity: 1;
  }

  .pad {
    padding: 0.75rem;
  }

  @media (pointer: coarse), (max-width: 760px) {
    .tree-row {
      height: 36px;
    }

    .tree-chevron,
    .tree-dl-btn {
      width: 2rem;
      height: 2rem;
    }

    .tree-dl-btn {
      opacity: 0.78;
    }

    .folder-btn {
      height: 32px;
      line-height: 32px;
      font-size: 13px;
    }
  }
</style>
