<script lang="ts">
  import type { Snippet } from 'svelte';
  import { cubicOut } from 'svelte/easing';
  import { slide } from 'svelte/transition';
  import ChevronDown from '@lucide/svelte/icons/chevron-down';
  import ChevronRight from '@lucide/svelte/icons/chevron-right';
  import Folder from '@lucide/svelte/icons/folder';
  import { folderParts } from '$lib/utils/format';

  interface Props {
    dir: string;
    displayDir?: string;
    depth?: number;
    collapsed: boolean;
    preferred?: boolean;
    onToggle: () => void;
    headerClass?: string;
    triggerClass?: string;
    meta?: Snippet;
    extra?: Snippet;
    children: Snippet;
  }

  let {
    dir,
    displayDir,
    depth = 0,
    collapsed,
    preferred = false,
    onToggle,
    headerClass = 'folder-header group-folder-header',
    triggerClass = 'group-summary-trigger',
    meta,
    extra,
    children,
  }: Props = $props();

  let parts = $derived(folderParts(displayDir || dir));
</script>

<div class="group-folder-block" class:is-nested={depth > 0} style:--nest-depth={depth}>
  <div class={headerClass} class:preferred-match={preferred}>
    <button type="button" class={triggerClass} aria-expanded={!collapsed} onclick={onToggle}>
      <span class="group-toggle-btn" aria-hidden="true">
        {#if collapsed}
          <ChevronRight size={13} />
        {:else}
          <ChevronDown size={13} />
        {/if}
      </span>
      <span class="group-folder-icon" aria-hidden="true">
        <Folder size={13} />
      </span>
      <span class="group-folder-label" title={dir || '(root)'}>
        <strong class="group-folder-name">{parts.name}</strong>
        {#if parts.parent}
          <span class="group-folder-parent folder-parent-mono">{parts.parent}</span>
        {/if}
      </span>
      {#if meta}
        <span class="group-folder-meta tabular-nums">
          {@render meta()}
        </span>
      {/if}
    </button>

    {@render extra?.()}
  </div>

  {#if !collapsed}
    <div transition:slide={{ duration: 140, easing: cubicOut }}>
      {@render children()}
    </div>
  {/if}
</div>

<style>
  .folder-header {
    display: flex;
    flex-wrap: nowrap;
    align-items: center;
    gap: 0.5rem;
    padding: 0.45rem 0.625rem 0.45rem 1.35rem;
  }

  .group-folder-block.is-nested {
    margin-left: calc(min(var(--nest-depth, 1), 4) * 1rem);
    border-left: 1px solid var(--color-border-strong);
  }

  .group-folder-block.is-nested > .folder-header {
    padding-left: 0.75rem;
  }

  .folder-parent-mono {
    max-width: 16rem;
    font-family: var(--font-mono);
  }

  @media (max-width: 820px) {
    .folder-header {
      flex-wrap: wrap;
      padding-left: 0.75rem;
    }
  }
</style>
