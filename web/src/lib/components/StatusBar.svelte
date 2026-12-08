<script lang="ts">
  import {
    ArrowDown,
    ArrowUp,
    FolderCheck,
    KeyRound,
    LoaderCircle,
    Menu,
    Plug,
    Unplug,
    Wifi,
  } from '@lucide/svelte';
  import StatusBadge from '$lib/components/StatusBadge.svelte';
  import { chatNotify } from '$lib/stores/chatNotify.svelte';
  import { layout, routeLabel } from '$lib/stores/layout.svelte';
  import { router } from '$lib/stores/router.svelte';
  import { daemonStatus } from '$lib/stores/status.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { formatSpeed } from '$lib/utils/format';

  interface Props {
    onOpenAuth: () => void;
    onOpenSettings: () => void;
  }

  let { onOpenAuth, onOpenSettings }: Props = $props();

  let connecting = $derived(
    daemonStatus.data.state === 'connecting' ||
      daemonStatus.data.state === 'handshaking' ||
      daemonStatus.data.state === 'reconnecting',
  );
  let activeAlertCount = $derived(
    daemonStatus.data.active_downloads + daemonStatus.data.active_uploads + chatNotify.totalUnread,
  );
</script>

<header class="status-bar">
  <div class="status-left">
    {#if layout.isMobile}
      <button
        type="button"
        class="btn btn-sm btn-ghost nav-menu-btn"
        aria-label="Open navigation menu"
        aria-expanded={layout.navOpen}
        aria-controls="mobile-nav-drawer"
        onclick={() => layout.toggleNav()}
      >
        <span class="menu-ico-wrap">
          <Menu size={15} />
          {#if activeAlertCount > 0}
            <span class="menu-dot" aria-hidden="true"></span>
          {/if}
        </span>
        <span class="nav-route-title">{routeLabel(router.current.id)}</span>
      </button>
    {/if}

    <StatusBadge kind="daemon" value={daemonStatus.data.state}>
      {#snippet leading()}
        {#if connecting}
          <span class="spin" aria-hidden="true"><LoaderCircle size={11} /></span>
        {:else}
          <Wifi size={12} />
        {/if}
      {/snippet}
    </StatusBadge>

    {#if !layout.isMobile}
      {#if daemonStatus.data.username}
        <span class="meta-user">{daemonStatus.data.username}</span>
      {/if}

      <span class="meta-item tabular-nums">
        <FolderCheck size={13} />
        {daemonStatus.data.shares_count.toLocaleString()} shared
        {#if daemonStatus.data.shares_scanning}
          <span class="badge badge-accent">
            <span class="spin" aria-hidden="true"><LoaderCircle size={10} /></span>
            scanning
          </span>
        {/if}
      </span>
    {/if}

    <span
      class="sse-pill"
      class:live={sse.state === 'connected'}
      title="Event stream status: {sse.state}"
    >
      <span
        class="sse-dot"
        class:pulse-dot={sse.state === 'connecting' || sse.state === 'reconnecting'}
        aria-hidden="true"
      ></span>
      {#if !layout.isMobile}
        {sse.state === 'connected'
          ? 'Live'
          : sse.state === 'connecting' || sse.state === 'reconnecting'
            ? 'Syncing...'
            : 'Stream offline'}
      {:else}
        <span class="sr-only">
          {sse.state === 'connected' ? 'Event stream live' : `Event stream ${sse.state}`}
        </span>
      {/if}
    </span>

    {#if daemonStatus.data.error}
      <span class="error-pill" title={daemonStatus.data.error}>{daemonStatus.data.error}</span>
    {/if}
  </div>

  <div class="status-right">
    {#if daemonStatus.data.need_setup}
      <button type="button" class="btn btn-sm btn-primary" onclick={onOpenSettings}>
        {layout.isMobile ? 'Setup' : 'Finish Setup'}
      </button>
    {/if}

    <span class="speed tabular-nums" title="Total download speed">
      <ArrowDown size={13} />
      {formatSpeed(daemonStatus.data.download_bps)}
    </span>

    <span class="speed tabular-nums" title="Total upload speed">
      <ArrowUp size={13} />
      {formatSpeed(daemonStatus.data.upload_bps)}
    </span>

    {#if daemonStatus.data.online}
      <button
        type="button"
        class="btn btn-sm btn-ghost"
        class:btn-icon={layout.isMobile}
        disabled={daemonStatus.actionBusy}
        aria-label={daemonStatus.actionBusy ? 'Disconnecting' : 'Disconnect'}
        title={daemonStatus.actionBusy ? 'Disconnecting...' : 'Disconnect'}
        onclick={() => daemonStatus.disconnect()}
      >
        <Unplug size={13} />
        {#if !layout.isMobile}
          {daemonStatus.actionBusy ? 'Disconnecting...' : 'Disconnect'}
        {/if}
      </button>
    {:else}
      <button
        type="button"
        class="btn btn-sm btn-primary"
        disabled={daemonStatus.actionBusy}
        onclick={() => daemonStatus.connect()}
      >
        {#if daemonStatus.actionBusy}
          <span class="spin" aria-hidden="true"><LoaderCircle size={13} /></span>
          {layout.isMobile ? '...' : 'Connecting...'}
        {:else}
          <Plug size={13} />
          Connect
        {/if}
      </button>
    {/if}

    <button
      type="button"
      class="btn btn-sm btn-ghost btn-icon"
      title="Configure API token"
      aria-label="Configure API token"
      onclick={onOpenAuth}
    >
      <KeyRound size={13} />
    </button>
  </div>
</header>

<style>
  .status-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem 0.65rem;
    min-height: 40px;
    padding: 0.35rem 0.875rem;
    padding-top: calc(0.35rem + env(safe-area-inset-top));
    background-color: var(--color-rail);
    border-bottom: 1px solid var(--color-border);
    flex-shrink: 0;
  }

  .status-left,
  .status-right {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.6rem;
    min-width: 0;
  }

  .nav-menu-btn {
    padding: 0 0.45rem;
    color: var(--color-text);
  }

  .menu-ico-wrap {
    position: relative;
    display: inline-flex;
  }

  .menu-dot {
    position: absolute;
    top: -1px;
    right: -2px;
    width: 6px;
    height: 6px;
    border-radius: var(--radius-pill);
    background-color: var(--color-accent);
  }

  .nav-route-title {
    font-weight: 600;
    font-size: 13px;
  }

  .meta-user {
    font-weight: 600;
    font-size: 12.5px;
    color: var(--color-text);
  }

  .meta-item,
  .speed,
  .sse-pill {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    color: var(--color-text-muted);
    font-size: 12px;
    white-space: nowrap;
  }

  .sse-dot {
    width: 6px;
    height: 6px;
    border-radius: var(--radius-pill);
    background-color: var(--color-warn);
  }

  .sse-pill.live .sse-dot {
    background-color: var(--color-ok);
  }

  .error-pill {
    max-width: 18rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--color-danger);
    font-size: 12px;
  }

  @media (max-width: 760px) {
    .status-bar {
      flex-wrap: nowrap;
      padding: 0.35rem 0.6rem;
      padding-top: calc(0.35rem + env(safe-area-inset-top));
      gap: 0.4rem;
    }

    .status-left,
    .status-right {
      flex-wrap: nowrap;
      gap: 0.35rem;
    }

    .error-pill {
      display: none;
    }

    .speed {
      font-size: 11px;
      gap: 0.15rem;
    }
  }
</style>
