<script lang="ts">
  import type { Snippet } from 'svelte';
  import X from '@lucide/svelte/icons/x';

  interface Props {
    open: boolean;
    labelledBy?: string;
    title?: string;
    maxWidth?: string;
    closeDisabled?: boolean;
    onClose?: () => void;
    headerActions?: Snippet;
    footer?: Snippet;
    children: Snippet;
  }

  let {
    open,
    labelledBy,
    title,
    maxWidth = 'min(94vw, 28rem)',
    closeDisabled = false,
    onClose,
    headerActions,
    footer,
    children,
  }: Props = $props();

  let dialogEl = $state<HTMLDialogElement | null>(null);

  $effect(() => {
    const el = dialogEl;
    if (!el) return;
    if (open) {
      if (!el.open) {
        el.showModal();
      }
    } else if (el.open) {
      el.close();
    }
  });

  function handleCancel(event: Event): void {
    if (closeDisabled) {
      event.preventDefault();
      return;
    }
    if (onClose) {
      event.preventDefault();
      onClose();
    }
  }

  function handleBackdropClick(event: MouseEvent): void {
    if (event.target === dialogEl && !closeDisabled) {
      onClose?.();
    }
  }
</script>

<dialog
  bind:this={dialogEl}
  class="modal-dialog"
  style:--modal-max-width={maxWidth}
  aria-labelledby={labelledBy}
  oncancel={handleCancel}
  onclick={handleBackdropClick}
>
  <div class="modal-card">
    {#if title}
      <header class="modal-shell-head">
        <h2 id={labelledBy} class="modal-shell-title">{title}</h2>
        <div class="modal-shell-actions">
          {@render headerActions?.()}
          {#if !closeDisabled && onClose}
            <button
              type="button"
              class="btn btn-sm btn-ghost btn-icon"
              title="Close"
              aria-label="Close"
              onclick={onClose}
            >
              <X size={14} />
            </button>
          {/if}
        </div>
      </header>
    {/if}
    {@render children()}
    {#if footer}
      <footer class="modal-actions">
        {@render footer()}
      </footer>
    {/if}
  </div>
</dialog>

<style>
  .modal-dialog {
    margin: auto;
    padding: 0;
    border: none;
    background: transparent;
    color: var(--color-text);
    max-width: var(--modal-max-width);
    width: 100%;
    opacity: 0;
    transform: translateY(6px) scale(0.985);
    transition:
      opacity var(--dur-med) var(--ease-out),
      transform var(--dur-med) var(--ease-out),
      overlay var(--dur-med) allow-discrete,
      display var(--dur-med) allow-discrete;
  }

  .modal-dialog[open] {
    opacity: 1;
    transform: translateY(0) scale(1);
  }

  @starting-style {
    .modal-dialog[open] {
      opacity: 0;
      transform: translateY(8px) scale(0.98);
    }
  }

  .modal-dialog::backdrop {
    background-color: transparent;
    backdrop-filter: blur(0px);
    transition:
      background-color var(--dur-med) var(--ease-out),
      backdrop-filter var(--dur-med) var(--ease-out),
      overlay var(--dur-med) allow-discrete,
      display var(--dur-med) allow-discrete;
  }

  .modal-dialog[open]::backdrop {
    background-color: var(--color-backdrop);
    backdrop-filter: blur(2px);
  }

  @starting-style {
    .modal-dialog[open]::backdrop {
      background-color: transparent;
      backdrop-filter: blur(0px);
    }
  }

  .modal-card {
    padding: 1.15rem;
    border-radius: var(--radius-lg);
    border: 1px solid var(--color-border-strong);
    background-color: var(--color-surface);
    box-shadow: var(--shadow-modal);
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
    max-height: calc(100dvh - 2rem);
    overflow-y: auto;
  }

  .modal-shell-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
  }

  .modal-shell-title {
    margin: 0;
    font-size: 15px;
    font-weight: 600;
  }

  .modal-shell-actions {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    flex-shrink: 0;
  }

  @media (max-width: 760px) {
    .modal-dialog {
      max-width: calc(100vw - 1.25rem);
    }

    .modal-card {
      padding: 1rem;
    }
  }
</style>
