<script lang="ts">
  interface Props {
    pct: number;
    tone: 'ok' | 'danger' | 'warn' | 'accent';
    label: string;
  }

  let { pct, tone, label }: Props = $props();
</script>

<div class="progress-wrap">
  <div class="progress-track">
    <div class="progress-fill tone-{tone}" style:width="{pct.toFixed(1)}%"></div>
  </div>
  <span class="tabular-nums progress-text">{label}</span>
</div>

<style>
  .progress-wrap {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
  }

  .progress-track {
    height: 5px;
    width: 100%;
    border-radius: 999px;
    background-color: var(--color-bg);
    overflow: hidden;
  }

  .progress-fill {
    height: 100%;
    background-color: var(--color-accent);
    transition: width 250ms linear;
  }

  .progress-fill.tone-ok {
    background-color: var(--color-ok);
  }

  .progress-fill.tone-warn {
    background-color: var(--color-warn);
  }

  .progress-fill.tone-danger {
    background-color: var(--color-danger);
  }

  .progress-text {
    font-size: 11px;
    color: var(--color-text-muted);
  }
</style>
