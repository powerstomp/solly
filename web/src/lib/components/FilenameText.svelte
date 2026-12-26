<script lang="ts">
  interface Props {
    name: string;
    class?: string;
  }

  let { name, class: className = '' }: Props = $props();

  let parts = $derived.by(() => {
    const dot = name.lastIndexOf('.');
    if (dot <= 0 || dot >= name.length - 1 || name.length - dot > 10) {
      return { stem: name, ext: '' };
    }
    return { stem: name.slice(0, dot), ext: name.slice(dot) };
  });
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
