<script lang="ts">
  import type { Snippet } from 'svelte';

  interface Props {
    open: boolean;
    labelledBy?: string;
    maxWidth?: string;
    closeDisabled?: boolean;
    onClose?: () => void;
    children: Snippet;
  }

  let {
    open,
    labelledBy,
    maxWidth = 'min(92vw, 28rem)',
    closeDisabled = false,
    onClose,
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
    {@render children()}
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
  }

  .modal-dialog::backdrop {
    background-color: var(--color-backdrop);
    backdrop-filter: blur(2px);
  }

  .modal-card {
    padding: 1.15rem;
    border-radius: 10px;
    border: 1px solid var(--color-border-strong);
    background-color: var(--color-surface);
    box-shadow: var(--shadow-modal);
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
    max-height: calc(100vh - 3rem);
  }
</style>
