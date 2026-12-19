<script lang="ts">
  import { PressedKeys } from 'runed';
  import { fade, fly } from 'svelte/transition';
  import ArrowDownUp from '@lucide/svelte/icons/arrow-down-up';
  import FolderOpen from '@lucide/svelte/icons/folder-open';
  import HardDrive from '@lucide/svelte/icons/hard-drive';
  import Heart from '@lucide/svelte/icons/heart';
  import MessageSquare from '@lucide/svelte/icons/message-square';
  import Search from '@lucide/svelte/icons/search';
  import Settings from '@lucide/svelte/icons/settings';
  import Users from '@lucide/svelte/icons/users';
  import X from '@lucide/svelte/icons/x';
  import { buildHref, router, type RouteId } from '$lib/stores/router.svelte';
  import { chatNotify } from '$lib/stores/chatNotify.svelte';
  import { layout, ROUTE_NAV_ITEMS } from '$lib/stores/layout.svelte';
  import { searchStateContext } from '$lib/stores/searchState.svelte';
  import { daemonStatus } from '$lib/stores/status.svelte';

  const searchState = searchStateContext.get();

  let activeDownloads = $derived(daemonStatus.data.active_downloads);
  let activeUploads = $derived(daemonStatus.data.active_uploads);
  let erroredTransfers = $derived(
    daemonStatus.data.errored_downloads + daemonStatus.data.errored_uploads,
  );

  const keys = new PressedKeys();
  keys.onKeys(['Escape'], () => {
    if (layout.navOpen) {
      layout.closeNav();
    }
  });

  function handleNav(event: MouseEvent, id: RouteId): void {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) {
      return;
    }
    event.preventDefault();
    layout.closeNav();
    router.navigate(id);
  }
</script>

{#snippet navIcon(id: RouteId)}
  {#if id === 'search'}
    <Search size={15} />
  {:else if id === 'transfers'}
    <ArrowDownUp size={15} />
  {:else if id === 'browse'}
    <FolderOpen size={15} />
  {:else if id === 'chat'}
    <MessageSquare size={15} />
  {:else if id === 'wishlists'}
    <Heart size={15} />
  {:else if id === 'shares'}
    <HardDrive size={15} />
  {:else if id === 'peers'}
    <Users size={15} />
  {:else}
    <Settings size={15} />
  {/if}
{/snippet}

{#snippet navList()}
  <ul class="nav-list">
    {#each ROUTE_NAV_ITEMS as item (item.id)}
      {@const active = router.current.id === item.id}
      <li>
        <a
          href={buildHref(item.id)}
          class="nav-link"
          class:active
          aria-current={active ? 'page' : undefined}
          onclick={(e) => handleNav(e, item.id)}
        >
          <span class="nav-icon">{@render navIcon(item.id)}</span>
          <span class="nav-label">{item.label}</span>
          {#if item.id === 'search' && searchState.backgroundSearchAlertCount > 0}
            <span class="badge badge-accent tabular-nums">
              {searchState.backgroundSearchAlertCount}
            </span>
          {:else if item.id === 'transfers' && (activeDownloads > 0 || activeUploads > 0 || erroredTransfers > 0)}
            <span class="nav-badges tabular-nums">
              {#if activeDownloads > 0}
                <span
                  class="badge badge-accent"
                  title="{activeDownloads} active download{activeDownloads === 1 ? '' : 's'}"
                >
                  ↓{activeDownloads}
                </span>
              {/if}
              {#if activeUploads > 0}
                <span
                  class="badge"
                  title="{activeUploads} active upload{activeUploads === 1 ? '' : 's'}"
                >
                  ↑{activeUploads}
                </span>
              {/if}
              {#if erroredTransfers > 0}
                <span
                  class="badge badge-danger"
                  title="{erroredTransfers} errored transfer{erroredTransfers === 1 ? '' : 's'}"
                >
                  !{erroredTransfers}
                </span>
              {/if}
            </span>
          {:else if item.id === 'chat' && chatNotify.totalUnread > 0}
            <span class="badge badge-accent tabular-nums">{chatNotify.totalUnread}</span>
          {:else if item.id === 'shares' && daemonStatus.data.shares_scanning}
            <span class="pulse-dot scan-dot" title="Scanning shares">
              <span class="sr-only">Scanning shares</span>
            </span>
          {/if}
        </a>
      </li>
    {/each}
  </ul>
{/snippet}

{#if layout.isMobile}
  {#if layout.navOpen}
    <div
      class="drawer-backdrop"
      role="presentation"
      transition:fade={{ duration: 140 }}
      onclick={() => layout.closeNav()}
    ></div>
    <nav
      id="mobile-nav-drawer"
      class="sidebar mobile-drawer"
      aria-label="Primary"
      transition:fly={{ x: -24, duration: 180 }}
    >
      <div class="drawer-head">
        <span class="drawer-brand">solly</span>
        <button
          type="button"
          class="btn btn-sm btn-ghost btn-icon"
          aria-label="Close navigation"
          onclick={() => layout.closeNav()}
        >
          <X size={15} />
        </button>
      </div>
      {@render navList()}
    </nav>
  {/if}
{:else}
  <nav class="sidebar" aria-label="Primary">
    {@render navList()}
  </nav>
{/if}

<style>
  .sidebar {
    display: flex;
    flex-direction: column;
    width: 11.25rem;
    flex-shrink: 0;
    background-color: var(--color-rail);
    border-right: 1px solid var(--color-border);
    padding: 0.65rem 0.5rem;
  }

  .drawer-backdrop {
    position: fixed;
    inset: 0;
    z-index: 44;
    background-color: var(--color-backdrop);
  }

  .mobile-drawer {
    position: fixed;
    top: 0;
    bottom: 0;
    left: 0;
    z-index: 48;
    width: min(74vw, 15.5rem);
    box-shadow: var(--shadow-modal);
    padding-top: calc(0.6rem + env(safe-area-inset-top));
    padding-bottom: calc(0.75rem + env(safe-area-inset-bottom));
  }

  .drawer-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.1rem 0.35rem 0.55rem 0.55rem;
    margin-bottom: 0.35rem;
    border-bottom: 1px solid var(--color-border);
  }

  .drawer-brand {
    font-size: 13.5px;
    font-weight: 700;
    letter-spacing: 0.02em;
    color: var(--color-text);
  }

  .nav-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    overflow-y: auto;
  }

  .nav-link {
    position: relative;
    display: flex;
    align-items: center;
    gap: 0.55rem;
    padding: 0.44rem 0.6rem;
    border-radius: var(--radius-sm);
    color: var(--color-text-muted);
    text-decoration: none;
    font-size: 12.5px;
    font-weight: 500;
    transition:
      background-color var(--dur-fast) var(--ease-out),
      color var(--dur-fast) var(--ease-out);
  }

  .nav-link:hover {
    background-color: var(--color-surface);
    color: var(--color-text);
  }

  .nav-link.active {
    background-color: var(--color-surface-elevated);
    color: var(--color-text);
  }

  .nav-link.active::before {
    content: '';
    position: absolute;
    left: 0;
    top: 22%;
    bottom: 22%;
    width: 2.5px;
    border-radius: var(--radius-pill);
    background-color: var(--color-accent);
  }

  .nav-icon {
    display: inline-flex;
    color: var(--color-text-muted);
    flex-shrink: 0;
  }

  .nav-link.active .nav-icon {
    color: var(--color-accent);
  }

  .nav-label {
    flex: 1;
  }

  .nav-badges {
    display: inline-flex;
    align-items: center;
    gap: 0.2rem;
  }

  .scan-dot {
    color: var(--color-accent);
  }
</style>
