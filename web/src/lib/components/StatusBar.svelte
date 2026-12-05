<script lang="ts">
  import { ArrowDown, ArrowUp, FolderCheck, KeyRound, Plug, Unplug, Wifi } from '@lucide/svelte';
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
</script>

<header class="status-bar">
  <div class="status-left">
    <span class="badge {statusTone}">
      <Wifi size={12} />
      {daemonStatus.data.state}
    </span>

    {#if daemonStatus.data.username}
      <span class="meta-item">{daemonStatus.data.username}</span>
    {/if}

    <span class="meta-item tabular-nums">
      <FolderCheck size={13} />
      {daemonStatus.data.shares_count.toLocaleString()} shared
      {#if daemonStatus.data.shares_scanning}
        <span class="badge badge-accent">scanning</span>
      {/if}
    </span>

    <span class="meta-item" title="Live SSE stream">
      SSE: <strong>{sse.state}</strong>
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
        class="btn btn-sm"
        disabled={daemonStatus.actionBusy}
        onclick={() => daemonStatus.disconnect()}
      >
        <Unplug size={13} />
        Disconnect
      </button>
    {:else}
      <button
        type="button"
        class="btn btn-sm btn-primary"
        disabled={daemonStatus.actionBusy}
        onclick={() => daemonStatus.connect()}
      >
        <Plug size={13} />
        Connect
      </button>
    {/if}

    <button type="button" class="btn btn-sm" title="Configure API token" onclick={onOpenAuth}>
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
    gap: 0.75rem;
    padding: 0.5rem 1rem;
    background-color: var(--color-surface);
    border-bottom: 1px solid var(--color-border);
  }

  .status-left,
  .status-right {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.75rem;
  }

  .meta-item,
  .speed {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    color: var(--color-text-muted);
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
</style>
