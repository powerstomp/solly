<script lang="ts">
  import Search from '@lucide/svelte/icons/search';
  import X from '@lucide/svelte/icons/x';

  interface Props {
    value: string;
    placeholder?: string;
    ariaLabel: string;
    compact?: boolean;
    showIcon?: boolean;
    onInput: (next: string) => void;
    onClear: () => void;
    onKeyDown?: (event: KeyboardEvent) => void;
    clearLabel?: string;
    class?: string;
  }

  let {
    value,
    placeholder = 'Filter...',
    ariaLabel,
    compact = false,
    showIcon = false,
    onInput,
    onClear,
    onKeyDown,
    clearLabel = 'Clear filter',
    class: className = '',
  }: Props = $props();
</script>

<div class="clearable-wrap {className}">
  {#if showIcon}
    <span class="clearable-ico" aria-hidden="true"><Search size={13} /></span>
  {/if}
  <input
    type="text"
    class="field clearable-input"
    class:field-sm={compact}
    class:with-icon={showIcon}
    class:with-clear={Boolean(value)}
    {value}
    {placeholder}
    aria-label={ariaLabel}
    oninput={(e) => onInput(e.currentTarget.value)}
    onkeydown={onKeyDown}
  />
  {#if value}
    <button
      type="button"
      class="clearable-btn"
      aria-label={clearLabel}
      title={clearLabel}
      onclick={onClear}
    >
      <X size={13} />
    </button>
  {/if}
</div>

<style>
  .clearable-wrap {
    position: relative;
    display: flex;
    align-items: center;
    min-width: 0;
  }

  .clearable-ico {
    position: absolute;
    left: 0.55rem;
    display: inline-flex;
    color: var(--color-text-dim);
    pointer-events: none;
  }

  .clearable-input {
    width: 100%;
    min-width: 0;
  }

  .clearable-input.with-icon {
    padding-left: 1.75rem;
  }

  .clearable-input.with-clear {
    padding-right: 1.85rem;
  }

  .clearable-btn {
    position: absolute;
    right: 0.25rem;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 1.65rem;
    height: 1.65rem;
    border: none;
    border-radius: var(--radius-xs);
    background: transparent;
    color: var(--color-text-muted);
    transition:
      background-color var(--dur-fast) var(--ease-out),
      color var(--dur-fast) var(--ease-out);
  }

  .clearable-btn:hover {
    background-color: var(--color-surface-hover);
    color: var(--color-text);
  }
</style>
