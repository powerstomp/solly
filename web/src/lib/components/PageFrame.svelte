<script lang="ts">
  import type { Snippet } from 'svelte';

  interface Props {
    label: string;
    onSubmit?: (event: SubmitEvent) => void;
    toolbar?: Snippet;
    subbar?: Snippet;
    children: Snippet;
  }

  let { label, onSubmit, toolbar, subbar, children }: Props = $props();
</script>

<section class="page-frame" aria-label={label}>
  {#if toolbar}
    {#if onSubmit}
      <form class="toolbar" onsubmit={onSubmit}>
        {@render toolbar()}
      </form>
    {:else}
      <div class="toolbar">
        {@render toolbar()}
      </div>
    {/if}
  {/if}

  {#if subbar}
    {@render subbar()}
  {/if}

  <div class="page-body">
    {@render children()}
  </div>
</section>

<style>
  .page-frame {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
  }

  .page-body {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }
</style>
