<script lang="ts">
  import { splitFilename } from '$lib/utils/format';

  interface Props {
    name: string;
    class?: string;
  }

  let { name, class: className = '' }: Props = $props();

  let parts = $derived(splitFilename(name));
</script>

<span class="fn-wrap {className}">
  <span class="fn-stem">{parts.stem}</span>{#if parts.ext}<span class="fn-ext">{parts.ext}</span
    >{/if}
</span>

<style>
  .fn-wrap {
    display: inline-flex;
    min-width: 0;
    max-width: 100%;
    vertical-align: bottom;
  }

  .fn-stem {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }

  .fn-ext {
    flex-shrink: 0;
    white-space: nowrap;
  }
</style>
