<script lang="ts">
  import type { Snippet } from 'svelte';

  interface Props {
    title: string;
    hint?: string;
    alert?: boolean;
    icon?: Snippet;
    children?: Snippet;
  }

  let { title, hint, alert = false, icon, children }: Props = $props();
</script>

<div class="state-center" role={alert ? 'alert' : undefined}>
  {#if icon}
    <span class="state-icon" aria-hidden="true">{@render icon()}</span>
  {/if}
  <h2 class="state-title">{title}</h2>
  {#if hint}
    <p class="state-hint">{hint}</p>
  {/if}
  {#if children}
    {@render children()}
  {/if}
</div>
