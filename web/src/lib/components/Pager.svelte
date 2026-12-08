<script lang="ts">
  interface Props {
    summary: string;
    offset: number;
    limit: number;
    total: number;
    onPrev: () => void;
    onNext: () => void;
  }

  let { summary, offset, limit, total, onPrev, onNext }: Props = $props();
</script>

<footer class="pager">
  <span class="muted tabular-nums">{summary}</span>
  <div class="pager-btns">
    <button type="button" class="btn btn-sm" disabled={offset === 0} onclick={onPrev}>
      Previous
    </button>
    <button type="button" class="btn btn-sm" disabled={offset + limit >= total} onclick={onNext}>
      Next
    </button>
  </div>
</footer>
