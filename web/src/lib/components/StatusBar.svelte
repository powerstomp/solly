<script lang="ts">
  import {
    ArrowDown,
    ArrowUp,
    FolderCheck,
    KeyRound,
    LoaderCircle,
    Plug,
    Unplug,
    Wifi,
  } from '@lucide/svelte';
  import { daemonStatus } from '$lib/stores/status.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { formatSpeed } from '$lib/utils/format';

  interface Props {
    onOpenAuth: () => void;
    onOpenSettings: () => void;
  }

  let { onOpenAuth, onOpenSettings }: Props = $props();

  let statusTone = $derived.by(() => {
    const s = daemonStatus.data.state;
    if (s === 'online') return 'badge-ok';
    if (s === 'connecting' || s === 'handshaking' || s === 'reconnecting') return 'badge-warn';
    if (s === 'auth_failed') return 'badge-danger';
    return '';
  });

  let connecting = $derived(
    daemonStatus.data.state === 'connecting' ||
      daemonStatus.data.state === 'handshaking' ||
      daemonStatus.data.state === 'reconnecting',
  );
</script>

<header class="status-bar">
  <div class="status-left">
    <span class="badge {statusTone}">
      {#if connecting}
        <span class="spin" aria-hidden="true"><LoaderCircle size={11} /></span>
      {:else}
        <Wifi size={12} />
      {/if}
      {daemonStatus.data.state}
    </span>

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

    <span
      class="sse-pill"
      class:live={sse.state === 'connected'}
      title="Event stream status: {sse.state}"
    >
      <span
        class="sse-dot"
        class:pulse-dot={sse.state === 'connecting' || sse.state === 'reconnecting'}
      ></span>
      {sse.state === 'connected'
        ? 'Live'
        : sse.state === 'connecting' || sse.state === 'reconnecting'
          ? 'Syncing...'
          : 'Stream offline'}
    </span>

    {#if daemonStatus.data.error}
      <span class="error-pill" title={daemonStatus.data.error}>{daemonStatus.data.error}</span>
    {/if}
  </div>

  <div class="status-right">
    {#if daemonStatus.data.need_setup}
      <button type="button" class="btn btn-sm btn-primary" onclick={onOpenSettings}>
        Finish Setup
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
        disabled={daemonStatus.actionBusy}
        onclick={() => daemonStatus.disconnect()}
      >
        <Unplug size={13} />
        {daemonStatus.actionBusy ? 'Disconnecting...' : 'Disconnect'}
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
          Connecting...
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
    gap: 0.65rem;
    min-height: 40px;
    padding: 0.35rem 0.875rem;
    background-color: var(--color-rail);
    border-bottom: 1px solid var(--color-border);
  }

  .status-left,
  .status-right {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.75rem;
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
  }

  .sse-dot {
    width: 6px;
    height: 6px;
    border-radius: 999px;
    background-color: var(--color-warn);
  }

  .sse-pill.live {
    color: var(--color-text-muted);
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
</style>
