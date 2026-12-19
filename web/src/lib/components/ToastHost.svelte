<script lang="ts">
  import { flip } from 'svelte/animate';
  import { fly } from 'svelte/transition';
  import X from '@lucide/svelte/icons/x';
  import { layout } from '$lib/stores/layout.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
</script>

{#if toasts.items.length > 0}
  <aside
    class="toast-host"
    class:mobile={layout.isMobile}
    aria-live="polite"
    aria-label="Notifications"
  >
    {#each toasts.items as item (item.id)}
      <div
        class="toast toast-{item.kind}"
        role={item.kind === 'error' ? 'alert' : 'status'}
        animate:flip={{ duration: 180 }}
        transition:fly={{ y: layout.isMobile ? -14 : 14, duration: 180 }}
      >
        <span class="toast-msg">{item.message}</span>
        <button
          type="button"
          class="toast-close"
          aria-label="Dismiss notification"
          onclick={() => toasts.dismiss(item.id)}
        >
          <X size={14} />
        </button>
      </div>
    {/each}
  </aside>
{/if}

<style>
  .toast-host {
    position: fixed;
    right: 1rem;
    bottom: 1rem;
    z-index: 60;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    max-width: 24rem;
    pointer-events: none;
  }

  .toast-host.mobile {
    top: calc(3.25rem + env(safe-area-inset-top));
    right: 0.75rem;
    left: 0.75rem;
    bottom: auto;
    max-width: none;
  }

  .toast {
    pointer-events: auto;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    padding: 0.625rem 0.75rem;
    border-radius: var(--radius-md);
    border: 1px solid var(--color-border-strong);
    background-color: var(--color-surface-elevated);
    box-shadow: var(--shadow-toast);
  }

  .toast-success {
    border-color: var(--color-ok-border);
  }

  .toast-error {
    border-color: var(--color-danger-border);
  }

  .toast-msg {
    font-size: 12.5px;
  }

  .toast-close {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 1.75rem;
    min-height: 1.75rem;
    padding: 0.15rem;
    border: none;
    border-radius: var(--radius-xs);
    background: transparent;
    color: var(--color-text-muted);
    transition:
      background-color var(--dur-fast) var(--ease-out),
      color var(--dur-fast) var(--ease-out);
  }

  .toast-close:hover {
    background-color: var(--color-surface-hover);
    color: var(--color-text);
  }
</style>
