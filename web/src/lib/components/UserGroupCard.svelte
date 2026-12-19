<script lang="ts">
  import type { Snippet } from 'svelte';
  import { cubicOut } from 'svelte/easing';
  import { slide } from 'svelte/transition';
  import ChevronDown from '@lucide/svelte/icons/chevron-down';
  import ChevronRight from '@lucide/svelte/icons/chevron-right';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';

  interface Props {
    username: string;
    collapsed: boolean;
    preferred?: boolean;
    onToggle: () => void;
    headerClass?: string;
    leftClass?: string;
    badges?: Snippet;
    summary?: Snippet;
    extra?: Snippet;
    children: Snippet;
  }

  let {
    username,
    collapsed,
    preferred = false,
    onToggle,
    headerClass = 'user-header group-user-header',
    leftClass = '',
    badges,
    summary,
    extra,
    children,
  }: Props = $props();
</script>

{#snippet headerCore()}
  <button
    type="button"
    class="group-toggle-btn"
    aria-expanded={!collapsed}
    aria-label={collapsed ? `Expand ${username}` : `Collapse ${username}`}
    onclick={onToggle}
  >
    {#if collapsed}
      <ChevronRight size={14} />
    {:else}
      <ChevronDown size={14} />
    {/if}
  </button>

  <button
    type="button"
    class="user-link user-title"
    onclick={() => void userInfoModal.open(username)}
  >
    {username}
  </button>

  {@render badges?.()}

  <button type="button" class="group-summary-trigger" aria-expanded={!collapsed} onclick={onToggle}>
    {@render summary?.()}
  </button>
{/snippet}

<section class="group-card" class:preferred-match={preferred}>
  <div class={headerClass}>
    {#if leftClass}
      <div class={leftClass}>
        {@render headerCore()}
      </div>
    {:else}
      {@render headerCore()}
    {/if}

    {@render extra?.()}
  </div>

  {#if !collapsed}
    <div class="group-folders-list" transition:slide={{ duration: 150, easing: cubicOut }}>
      {@render children()}
    </div>
  {/if}
</section>

<style>
  .user-header {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
    padding: 0.45rem 0.625rem;
  }

  .user-title {
    font-weight: 600;
    flex-shrink: 0;
  }
</style>
