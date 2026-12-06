<script lang="ts">
  import {
    ArrowDownUp,
    FolderOpen,
    HardDrive,
    Heart,
    MessageSquare,
    Search,
    Settings,
    Users,
  } from '@lucide/svelte';
  import { buildHref, router, type RouteId } from '$lib/stores/router.svelte';
  import { chatNotify } from '$lib/stores/chatNotify.svelte';
  import { daemonStatus } from '$lib/stores/status.svelte';

  const NAV_ITEMS: Array<{ id: RouteId; label: string }> = [
    { id: 'search', label: 'Search' },
    { id: 'transfers', label: 'Transfers' },
    { id: 'browse', label: 'Browse' },
    { id: 'chat', label: 'Chat' },
    { id: 'wishlists', label: 'Wishlists' },
    { id: 'shares', label: 'Shares' },
    { id: 'peers', label: 'Peers' },
    { id: 'settings', label: 'Settings' },
  ];

  let activeTransferCount = $derived(
    daemonStatus.data.active_downloads + daemonStatus.data.active_uploads,
  );

  function handleNav(event: MouseEvent, id: RouteId): void {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) {
      return;
    }
    event.preventDefault();
    router.navigate(id);
  }
</script>

<nav class="sidebar" aria-label="Primary">
  <div class="brand">
    <span class="brand-mark">s</span>
    <span class="brand-name">sovlseek</span>
  </div>

  <ul class="nav-list">
    {#each NAV_ITEMS as item (item.id)}
      {@const active = router.current.id === item.id}
      <li>
        <a
          href={buildHref(item.id)}
          class="nav-link"
          class:active
          aria-current={active ? 'page' : undefined}
          onclick={(e) => handleNav(e, item.id)}
        >
          <span class="nav-icon">
            {#if item.id === 'search'}
              <Search size={15} />
            {:else if item.id === 'transfers'}
              <ArrowDownUp size={15} />
            {:else if item.id === 'browse'}
              <FolderOpen size={15} />
            {:else if item.id === 'chat'}
              <MessageSquare size={15} />
            {:else if item.id === 'wishlists'}
              <Heart size={15} />
            {:else if item.id === 'shares'}
              <HardDrive size={15} />
            {:else if item.id === 'peers'}
              <Users size={15} />
            {:else}
              <Settings size={15} />
            {/if}
          </span>
          <span class="nav-label">{item.label}</span>
          {#if item.id === 'transfers' && activeTransferCount > 0}
            <span class="badge badge-accent tabular-nums">{activeTransferCount}</span>
          {:else if item.id === 'chat' && chatNotify.totalUnread > 0}
            <span class="badge badge-accent tabular-nums">{chatNotify.totalUnread}</span>
          {:else if item.id === 'shares' && daemonStatus.data.shares_scanning}
            <span class="pulse-dot scan-dot" title="Scanning shares"></span>
          {/if}
        </a>
      </li>
    {/each}
  </ul>
</nav>

<style>
  .sidebar {
    display: flex;
    flex-direction: column;
    width: 11rem;
    flex-shrink: 0;
    background-color: var(--color-rail);
    border-right: 1px solid var(--color-border);
    padding: 0.65rem 0.45rem;
    gap: 0.65rem;
  }

  .brand {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    padding: 0.2rem 0.55rem 0.45rem;
    font-weight: 700;
    font-size: 13.5px;
    letter-spacing: -0.01em;
  }

  .brand-mark {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 1.35rem;
    height: 1.35rem;
    border-radius: 5px;
    background-color: var(--color-accent);
    color: #fff;
    font-family: var(--font-mono);
    font-size: 12px;
  }

  .nav-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
  }

  .nav-link {
    display: flex;
    align-items: center;
    gap: 0.55rem;
    padding: 0.42rem 0.55rem;
    border-radius: 6px;
    color: var(--color-text-muted);
    text-decoration: none;
    font-size: 12.5px;
    font-weight: 500;
    transition:
      background-color 100ms ease,
      color 100ms ease;
  }

  .nav-link:hover {
    background-color: var(--color-surface);
    color: var(--color-text);
  }

  .nav-link.active {
    background-color: var(--color-surface-elevated);
    color: var(--color-text);
  }

  .nav-icon {
    display: inline-flex;
    color: var(--color-text-muted);
  }

  .nav-link.active .nav-icon {
    color: var(--color-accent);
  }

  .nav-label {
    flex: 1;
  }

  .scan-dot {
    color: var(--color-accent);
  }

  @media (max-width: 760px) {
    .sidebar {
      width: 100%;
      flex-direction: row;
      align-items: center;
      overflow-x: auto;
      border-right: none;
      border-bottom: 1px solid var(--color-border);
      padding: 0.45rem 0.625rem;
    }

    .brand {
      display: none;
    }

    .nav-list {
      flex-direction: row;
    }
  }
</style>
