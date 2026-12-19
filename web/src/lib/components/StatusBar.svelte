<script lang="ts">
  import { fly } from 'svelte/transition';
  import {
    IsDocumentVisible,
    onClickOutside,
    PressedKeys,
    resource,
    useInterval,
    watch,
  } from 'runed';
  import Activity from '@lucide/svelte/icons/activity';
  import ArrowDown from '@lucide/svelte/icons/arrow-down';
  import ArrowUp from '@lucide/svelte/icons/arrow-up';
  import FolderCheck from '@lucide/svelte/icons/folder-check';
  import KeyRound from '@lucide/svelte/icons/key-round';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Menu from '@lucide/svelte/icons/menu';
  import Plug from '@lucide/svelte/icons/plug';
  import Unplug from '@lucide/svelte/icons/unplug';
  import Wifi from '@lucide/svelte/icons/wifi';
  import StatusBadge from '$lib/components/StatusBadge.svelte';
  import { unwrap } from '$lib/api/client';
  import { getDiagnostics } from '$lib/api/generated/sdk.gen';
  import { chatNotify } from '$lib/stores/chatNotify.svelte';
  import { layout, routeLabel } from '$lib/stores/layout.svelte';
  import { router } from '$lib/stores/router.svelte';
  import { daemonStatus } from '$lib/stores/status.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import {
    formatBytes,
    formatCountdown,
    formatDurationMs,
    formatIntervalSec,
    formatSpeed,
  } from '$lib/utils/format';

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

  let diagOpen = $state(false);
  let diagBox = $state<HTMLElement | undefined>();
  let diagBtn = $state<HTMLButtonElement | undefined>();
  const docVisible = new IsDocumentVisible();

  const diagRes = resource(
    () => diagOpen,
    async (open, _prev, { signal }) => {
      if (!open) return null;
      return unwrap(getDiagnostics({ signal }));
    },
    { lazy: true },
  );

  const diagPoll = useInterval(2000, {
    immediate: false,
    callback: () => {
      if (diagOpen && docVisible.current) {
        void diagRes.refetch();
      }
    },
  });

  watch(
    () => [diagOpen, docVisible.current] as const,
    ([open, visible]) => {
      if (open && visible) {
        diagPoll.resume();
      } else {
        diagPoll.pause();
      }
    },
  );

  onClickOutside(
    () => diagBox,
    (event) => {
      if (diagBtn && event.target instanceof Node && diagBtn.contains(event.target)) {
        return;
      }
      diagOpen = false;
    },
  );

  const keys = new PressedKeys();
  keys.onKeys(['Escape'], () => {
    if (diagOpen) {
      diagOpen = false;
      diagBtn?.focus();
    }
  });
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

    <span
      title={daemonStatus.data.server_addr ? `Server: ${daemonStatus.data.server_addr}` : undefined}
    >
      <StatusBadge kind="daemon" value={daemonStatus.data.state}>
        {#snippet leading()}
          {#if connecting}
            <span class="spin" aria-hidden="true"><LoaderCircle size={11} /></span>
          {:else}
            <Wifi size={12} />
          {/if}
        {/snippet}
      </StatusBadge>
    </span>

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

    <div class="diag-anchor">
      <button
        type="button"
        bind:this={diagBtn}
        class="sse-pill diag-trigger"
        class:live={sse.state === 'connected'}
        class:open={diagOpen}
        aria-expanded={diagOpen}
        aria-controls="runtime-diag-popover"
        title="Event stream: {sse.state}{sse.lastError
          ? ` (${sse.lastError})`
          : ''} · Click for runtime metrics"
        onclick={() => (diagOpen = !diagOpen)}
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
        <Activity size={11} class="diag-ico" />
      </button>

      {#if diagOpen}
        {@const d = diagRes.current}
        <div
          id="runtime-diag-popover"
          class="diag-popover panel"
          bind:this={diagBox}
          role="dialog"
          aria-label="Daemon runtime metrics"
          transition:fly={{ y: -6, duration: 140 }}
        >
          <div class="diag-head">
            <strong>Daemon Runtime</strong>
            <span class="muted tabular-nums">
              {#if d}
                Port {d.listen_port || '-'} · {d.active_peers} peers
              {:else}
                Loading...
              {/if}
            </span>
          </div>
          {#if d}
            <dl class="diag-grid tabular-nums">
              <div>
                <dt>Inbound queries</dt>
                <dd>
                  {d.inbound_queries_per_sec.toFixed(1)}/s ({d.inbound_queries_total.toLocaleString()})
                </dd>
              </div>
              <div>
                <dt>Replies / drops / skip</dt>
                <dd>
                  {d.inbound_replies_total.toLocaleString()} / {d.inbound_dropped_total.toLocaleString()}
                  / {d.inbound_skipped_total.toLocaleString()}
                </dd>
              </div>
              <div>
                <dt>Search queues</dt>
                <dd>
                  eval {d.search_eval_queue} · send {d.search_send_queue} ({d.search_sessions} tabs)
                </dd>
              </div>
              <div>
                <dt>Runtime</dt>
                <dd>
                  {d.goroutines} goroutines · {formatBytes(d.heap_alloc_bytes)}
                </dd>
              </div>
              <div>
                <dt>Distrib tree</dt>
                <dd>
                  {#if d.is_server_parent}
                    Root · {d.distrib_children} children
                  {:else if d.has_distrib_parent}
                    Lvl {d.distrib_branch_level}{d.distrib_branch_root
                      ? ` (${d.distrib_branch_root})`
                      : ''} · {d.distrib_children} children
                  {:else}
                    No parent · {d.distrib_children} children
                  {/if}
                </dd>
              </div>
              <div>
                <dt>Event drops</dt>
                <dd>{d.events_dropped_total.toLocaleString()}</dd>
              </div>
              <div>
                <dt>Browse cache</dt>
                <dd>{d.browse_cache_users} users · {formatBytes(d.browse_cache_bytes)}</dd>
              </div>
              <div>
                <dt>Last share scan</dt>
                <dd>{d.last_scan_duration_ms ? formatDurationMs(d.last_scan_duration_ms) : '-'}</dd>
              </div>
              <div>
                <dt>Wishlist loop</dt>
                <dd>
                  {#if d.wishlist_interval_sec > 0}
                    {formatIntervalSec(d.wishlist_interval_sec)}{d.next_wishlist_at
                      ? ` · next ${formatCountdown(d.next_wishlist_at)}`
                      : ''}
                  {:else}
                    Off
                  {/if}
                </dd>
              </div>
            </dl>
          {:else if diagRes.error}
            <p class="diag-err">
              {diagRes.error instanceof Error ? diagRes.error.message : 'Failed to load metrics'}
            </p>
          {/if}
        </div>
      {/if}
    </div>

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

  .diag-anchor {
    position: relative;
    display: inline-flex;
  }

  .diag-trigger {
    border: 1px solid transparent;
    border-radius: var(--radius-pill);
    background: transparent;
    padding: 0.15rem 0.42rem;
    cursor: pointer;
    transition:
      background-color var(--dur-fast) var(--ease-out),
      border-color var(--dur-fast) var(--ease-out);
  }

  .diag-trigger:hover,
  .diag-trigger.open {
    background-color: var(--color-surface-elevated);
    border-color: var(--color-border-strong);
    color: var(--color-text);
  }

  :global(.diag-ico) {
    opacity: 0.65;
  }

  .diag-popover {
    position: absolute;
    top: calc(100% + 0.4rem);
    left: 0;
    z-index: 45;
    width: min(24rem, calc(100vw - 1.5rem));
    padding: 0.7rem 0.8rem;
    box-shadow: var(--shadow-popover);
  }

  .diag-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    margin-bottom: 0.55rem;
    font-size: 12.5px;
  }

  .diag-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.5rem 0.75rem;
    margin: 0;
  }

  .diag-grid dt {
    font-size: 10.5px;
    color: var(--color-text-dim);
    text-transform: uppercase;
    letter-spacing: 0.03em;
  }

  .diag-grid dd {
    margin: 0.1rem 0 0;
    font-size: 12px;
    color: var(--color-text);
  }

  .diag-err {
    margin: 0;
    color: var(--color-danger);
    font-size: 12px;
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
