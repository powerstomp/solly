<script lang="ts">
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';

  interface Props {
    title?: string;
    hint?: string;
    compact?: boolean;
  }

  let { title = 'Loading...', hint = '', compact = false }: Props = $props();
</script>

<div class="loading-state" class:compact role="status" aria-live="polite">
  <div class="loading-inner">
    <span class="spin loading-icon" aria-hidden="true">
      <LoaderCircle size={compact ? 18 : 24} />
    </span>
    <div class="loading-copy">
      <strong class="loading-title">{title}</strong>
      {#if hint}
        <span class="loading-hint">{hint}</span>
      {/if}
    </div>
  </div>
</div>

<style>
  .loading-state {
    flex: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 2rem 1.25rem;
    min-height: 8rem;
  }

  .loading-state.compact {
    padding: 1rem;
    min-height: 4rem;
  }

  .loading-inner {
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
    gap: 0.65rem;
    max-width: 24rem;
  }

  .compact .loading-inner {
    flex-direction: row;
    text-align: left;
  }

  .loading-icon {
    display: inline-flex;
    color: var(--color-accent);
  }

  .loading-copy {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
  }

  .loading-title {
    font-size: 13.5px;
    font-weight: 600;
    color: var(--color-text);
  }

  .loading-hint {
    font-size: 12px;
    color: var(--color-text-muted);
  }
</style>
