<script lang="ts">
  import { Dialog } from 'bits-ui';
  import { KeyRound } from '@lucide/svelte';
  import { auth } from '$lib/stores/auth.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { daemonStatus } from '$lib/stores/status.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { toasts } from '$lib/stores/toast.svelte';

  interface Props {
    open: boolean;
    onOpenChange: (next: boolean) => void;
  }

  let { open, onOpenChange }: Props = $props();
  let tokenInput = $state('');
  let submitting = $state(false);
  let errorMsg = $state('');

  $effect(() => {
    if (open) {
      tokenInput = auth.token;
      errorMsg = '';
    }
  });

  async function handleSubmit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    errorMsg = '';
    submitting = true;
    try {
      auth.setToken(tokenInput);
      await daemonStatus.refresh();
      await transfersStore.refresh();
      sse.restart();
      onOpenChange(false);
      toasts.success('Authenticated with sovlseekd');
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Invalid token or daemon unreachable';
      auth.markRequired();
    } finally {
      submitting = false;
    }
  }
</script>

<Dialog.Root open={open || auth.required} {onOpenChange}>
  <Dialog.Portal>
    <Dialog.Overlay class="modal-overlay" />
    <Dialog.Content class="modal-content">
      <div class="modal-header">
        <KeyRound size={18} />
        <Dialog.Title class="modal-title">Daemon Authentication</Dialog.Title>
      </div>
      <Dialog.Description class="modal-desc">
        Enter the HTTP bearer token configured for <code>sovlseekd</code>. It is stored locally in
        your browser.
      </Dialog.Description>

      <form class="modal-form" onsubmit={handleSubmit}>
        <label class="field-group">
          <span>Bearer Token</span>
          <input
            class="field"
            type="password"
            bind:value={tokenInput}
            placeholder="http_auth_token"
            autocomplete="current-password"
          />
        </label>

        {#if errorMsg}
          <p class="modal-error" role="alert">{errorMsg}</p>
        {/if}

        <footer class="modal-actions">
          {#if !auth.required}
            <button type="button" class="btn" onclick={() => onOpenChange(false)}>Cancel</button>
          {/if}
          <button type="submit" class="btn btn-primary" disabled={submitting}>
            {submitting ? 'Verifying...' : 'Save & Connect'}
          </button>
        </footer>
      </form>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>

<style>
  :global(.modal-overlay) {
    position: fixed;
    inset: 0;
    z-index: 50;
    background-color: rgb(0 0 0 / 0.65);
    backdrop-filter: blur(2px);
  }

  :global(.modal-content) {
    position: fixed;
    top: 50%;
    left: 50%;
    z-index: 51;
    width: min(92vw, 26rem);
    transform: translate(-50%, -50%);
    padding: 1.25rem;
    border-radius: 10px;
    border: 1px solid var(--color-border-strong);
    background-color: var(--color-surface);
    box-shadow: 0 20px 50px rgb(0 0 0 / 0.55);
  }

  .modal-header {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    margin-bottom: 0.375rem;
  }

  :global(.modal-title) {
    margin: 0;
    font-size: 15px;
    font-weight: 600;
  }

  :global(.modal-desc) {
    margin: 0 0 1rem;
    color: var(--color-text-muted);
    font-size: 12.5px;
  }

  .modal-form {
    display: flex;
    flex-direction: column;
    gap: 0.875rem;
  }

  .field-group {
    display: flex;
    flex-direction: column;
    gap: 0.375rem;
    font-size: 12.5px;
    color: var(--color-text-muted);
  }

  .modal-error {
    margin: 0;
    color: var(--color-danger);
    font-size: 12px;
  }

  .modal-actions {
    display: flex;
    justify-content: flex-end;
    gap: 0.5rem;
  }
</style>
