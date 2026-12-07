<script lang="ts">
  import { X } from '@lucide/svelte';
  import { toasts } from '$lib/stores/toast.svelte';
</script>

{#if toasts.items.length > 0}
  <aside class="toast-host" aria-live="polite" aria-label="Notifications">
    {#each toasts.items as item (item.id)}
      <div class="toast toast-{item.kind}" role="status">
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
  }

  .toast {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    padding: 0.625rem 0.75rem;
    border-radius: 8px;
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
    padding: 0.15rem;
    border: none;
    background: transparent;
    color: var(--color-text-muted);
  }

  .toast-close:hover {
    color: var(--color-text);
  }
</style>
