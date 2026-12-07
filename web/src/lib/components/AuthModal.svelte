<script lang="ts">
  import { KeyRound, LoaderCircle } from '@lucide/svelte';
  import ModalDialog from '$lib/components/ModalDialog.svelte';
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

  let isVisible = $derived(open || auth.required);

  $effect(() => {
    if (isVisible) {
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
      toasts.success('Authenticated with solly');
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Invalid token or daemon unreachable';
      auth.markRequired();
    } finally {
      submitting = false;
    }
  }
</script>

<ModalDialog
  open={isVisible}
  labelledBy="auth-modal-title"
  maxWidth="min(92vw, 26rem)"
  closeDisabled={auth.required}
  onClose={() => onOpenChange(false)}
>
  <div class="modal-header">
    <KeyRound size={18} />
    <h2 id="auth-modal-title" class="modal-title">Daemon Authentication</h2>
  </div>
  <p class="modal-desc">
    Enter the HTTP bearer token configured for <code>solly</code>. It is stored locally in your
    browser.
  </p>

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
        {#if submitting}
          <span class="spin" aria-hidden="true"><LoaderCircle size={13} /></span>
          Verifying...
        {:else}
          Save & Connect
        {/if}
      </button>
    </footer>
  </form>
</ModalDialog>

<style>
  .modal-header {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    margin-bottom: 0.375rem;
  }

  .modal-title {
    margin: 0;
    font-size: 15px;
    font-weight: 600;
  }

  .modal-desc {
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
