<script lang="ts">
  import { badgeClassForTone, presentStatus, type BadgeKind } from '$lib/utils/status';
  import type { Snippet } from 'svelte';

  interface Props {
    kind: BadgeKind;
    value: string | undefined | null;
    suffix?: string;
    leading?: Snippet;
  }

  let { kind, value, suffix = '', leading }: Props = $props();

  let meta = $derived(presentStatus(kind, value));
  let toneClass = $derived(badgeClassForTone(meta.tone));
</script>

<span class="badge {toneClass}">
  {#if leading}
    {@render leading()}
  {/if}
  {meta.label}{#if suffix}{' '}{suffix}{/if}
</span>
