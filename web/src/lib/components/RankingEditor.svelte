<script lang="ts">
  import { flip } from 'svelte/animate';
  import { StateHistory } from 'runed';
  import { GripVertical, Redo2, RotateCcw, Sparkles, Undo2 } from '@lucide/svelte';
  import {
    createDefaultRankConfig,
    moveRankRule,
    normalizeRankConfig,
    reorderRankRule,
    type BitDepthPreference,
    type RankRuleId,
    type SearchRankConfig,
  } from '$lib/stores/rankHelpers';

  interface Props {
    value: SearchRankConfig;
    onchange: (next: SearchRankConfig) => void;
  }

  let { value, onchange }: Props = $props();

  const RULE_LABELS: Record<RankRuleId, { title: string; hint: string }> = {
    format: {
      title: 'Format order',
      hint: 'Comma list of extensions (supports "lossless")',
    },
    bitdepth: {
      title: 'Bit depth',
      hint: 'Preference among lossless files',
    },
    log: {
      title: 'Folder has .log',
      hint: 'Prefer folders with a .log companion file',
    },
    buddy: {
      title: 'Buddy peer',
      hint: 'Prefer peers on your buddies list',
    },
    slot: {
      title: 'Free upload slot',
      hint: 'Prefer peers without a transfer queue',
    },
    speed: {
      title: 'Upload speed',
      hint: 'Prefer faster peer upload speeds',
    },
    queue: {
      title: 'Shorter queue',
      hint: 'Prefer smaller queue lengths',
    },
  };

  let listEl = $state<HTMLDivElement | null>(null);
  let dragIndex = $state<number | null>(null);
  let dropIndex = $state<number | null>(null);
  let draggingCutoff = $state(false);
  let dropCutoff = $state<number | null>(null);

  const history = new StateHistory(
    () => value,
    (next) => onchange(normalizeRankConfig(next)),
    { capacity: 25 },
  );

  function updateRank(patch: Partial<SearchRankConfig>): void {
    onchange(normalizeRankConfig({ ...value, ...patch }));
  }

  function targetIndexForY(clientY: number): number {
    if (!listEl) return dragIndex ?? 0;
    const rows = listEl.querySelectorAll<HTMLElement>('.rank-row');
    for (let idx = 0; idx < rows.length; idx++) {
      const rect = rows[idx]!.getBoundingClientRect();
      if (clientY < rect.bottom) {
        return idx;
      }
    }
    return Math.max(0, rows.length - 1);
  }

  function cutoffForY(clientY: number): number {
    if (!listEl) return value.matchCutoff;
    const rows = listEl.querySelectorAll<HTMLElement>('.rank-row');
    let enabledSeen = 0;
    for (let idx = 0; idx < rows.length && idx < value.rules.length; idx++) {
      if (!value.rules[idx]?.enabled) continue;
      const rect = rows[idx]!.getBoundingClientRect();
      if (clientY >= rect.top + rect.height / 2) {
        enabledSeen++;
      }
    }
    return enabledSeen;
  }

  function handleHandlePointerDown(event: PointerEvent, index: number): void {
    if (event.button !== 0) return;
    event.preventDefault();
    const pointerId = event.pointerId;
    dragIndex = index;
    dropIndex = index;

    const onMove = (moveEv: PointerEvent) => {
      if (moveEv.pointerId !== pointerId) return;
      dropIndex = targetIndexForY(moveEv.clientY);
    };

    const finish = (endEv: PointerEvent) => {
      if (endEv.pointerId !== pointerId) return;
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', finish);
      window.removeEventListener('pointercancel', finish);
      if (dragIndex !== null && dropIndex !== null && dragIndex !== dropIndex) {
        updateRank({ rules: reorderRankRule(value.rules, dragIndex, dropIndex) });
      }
      dragIndex = null;
      dropIndex = null;
    };

    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', finish);
    window.addEventListener('pointercancel', finish);
  }

  function handleCutoffPointerDown(event: PointerEvent): void {
    if (event.button !== 0) return;
    event.preventDefault();
    const pointerId = event.pointerId;
    draggingCutoff = true;
    dropCutoff = value.matchCutoff;

    const onMove = (moveEv: PointerEvent) => {
      if (moveEv.pointerId !== pointerId) return;
      dropCutoff = cutoffForY(moveEv.clientY);
    };

    const finish = (endEv: PointerEvent) => {
      if (endEv.pointerId !== pointerId) return;
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', finish);
      window.removeEventListener('pointercancel', finish);
      const nextCutoff = dropCutoff;
      draggingCutoff = false;
      dropCutoff = null;
      if (nextCutoff !== null && nextCutoff !== value.matchCutoff) {
        updateRank({ matchCutoff: nextCutoff });
      }
    };

    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', finish);
    window.addEventListener('pointercancel', finish);
  }

  let enabledRulesCount = $derived(value.rules.filter((r) => r.enabled).length);
  let committedCutoff = $derived(Math.min(enabledRulesCount, Math.max(0, value.matchCutoff)));
  let previewCutoff = $derived(
    Math.min(enabledRulesCount, Math.max(0, dropCutoff ?? value.matchCutoff)),
  );

  type DisplayItem =
    | { kind: 'cutoff'; key: '__cutoff__' }
    | { kind: 'rule'; key: RankRuleId; rule: SearchRankConfig['rules'][number]; index: number };

  let displayItems = $derived.by((): DisplayItem[] => {
    const items: DisplayItem[] = [];
    if (committedCutoff === 0) {
      items.push({ kind: 'cutoff', key: '__cutoff__' });
    }
    let enabledSeen = 0;
    let inserted = committedCutoff === 0;
    for (let i = 0; i < value.rules.length; i++) {
      const rule = value.rules[i]!;
      items.push({ kind: 'rule', key: rule.id, rule, index: i });
      if (rule.enabled) {
        enabledSeen++;
        if (!inserted && enabledSeen === committedCutoff) {
          items.push({ kind: 'cutoff', key: '__cutoff__' });
          inserted = true;
        }
      }
    }
    if (!inserted) {
      items.push({ kind: 'cutoff', key: '__cutoff__' });
    }
    return items;
  });

  function enabledPositionAt(index: number): number {
    let pos = 0;
    for (let k = 0; k <= index; k++) {
      if (value.rules[k]?.enabled) pos++;
    }
    return value.rules[index]?.enabled ? pos : 0;
  }

  function handleHandleKeyDown(event: KeyboardEvent, index: number): void {
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      updateRank({ rules: moveRankRule(value.rules, index, -1) });
    } else if (event.key === 'ArrowDown') {
      event.preventDefault();
      updateRank({ rules: moveRankRule(value.rules, index, 1) });
    }
  }

  function handleCutoffKeyDown(event: KeyboardEvent): void {
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      updateRank({ matchCutoff: Math.max(0, value.matchCutoff - 1) });
    } else if (event.key === 'ArrowDown') {
      event.preventDefault();
      updateRank({ matchCutoff: Math.min(enabledRulesCount, value.matchCutoff + 1) });
    }
  }
</script>

<div class="rank-editor" class:dragging-active={dragIndex !== null || draggingCutoff}>
  <div class="rank-head">
    <span class="rank-caption">
      Drag handles to set priority when <strong>Recommended</strong> sort is active.
    </span>
    <div class="rank-head-actions">
      <button
        type="button"
        class="btn btn-sm btn-ghost"
        class:cutoff-header-active={value.matchCutoff > 0}
        disabled={enabledRulesCount === 0}
        onclick={() =>
          updateRank({ matchCutoff: value.matchCutoff > 0 ? 0 : Math.min(2, enabledRulesCount) })}
        title={value.matchCutoff > 0
          ? 'Turn off result highlighting'
          : 'Highlight results matching top rules'}
      >
        <Sparkles size={12} />
        {value.matchCutoff > 0 ? 'Highlight: Off' : 'Highlight'}
      </button>
      <button
        type="button"
        class="btn btn-sm btn-ghost btn-icon"
        disabled={!history.canUndo}
        onclick={() => history.undo()}
        title="Undo ranking change"
        aria-label="Undo ranking change"
      >
        <Undo2 size={12} />
      </button>
      <button
        type="button"
        class="btn btn-sm btn-ghost btn-icon"
        disabled={!history.canRedo}
        onclick={() => history.redo()}
        title="Redo ranking change"
        aria-label="Redo ranking change"
      >
        <Redo2 size={12} />
      </button>
      <button
        type="button"
        class="btn btn-sm btn-ghost"
        onclick={() => onchange(createDefaultRankConfig())}
        title="Restore default ranking order"
      >
        <RotateCcw size={12} />
        Reset
      </button>
    </div>
  </div>

  <div class="rank-list" role="list" bind:this={listEl}>
    {#each displayItems as item (item.key)}
      <div class="rank-slot" role="listitem" animate:flip={{ duration: 150 }}>
        {#if item.kind === 'cutoff'}
          <div
            class="cutoff-divider"
            class:is-off={previewCutoff === 0}
            class:is-dragging={draggingCutoff}
          >
            <button
              type="button"
              class="drag-handle cutoff-handle"
              aria-label="Move highlight cutoff (drag or use Up/Down arrow keys)"
              title="Drag or use Up/Down arrow keys to adjust highlight cutoff"
              onpointerdown={handleCutoffPointerDown}
              onkeydown={handleCutoffKeyDown}
            >
              <GripVertical size={13} />
            </button>
            <Sparkles size={12} class="cutoff-ico" />
            <span class="cutoff-label">
              {#if previewCutoff > 0}
                Highlight cutoff · top {previewCutoff} enabled rule{previewCutoff === 1 ? '' : 's'}
              {:else}
                Highlight cutoff · Off — drag down or press ↓ to highlight top rules
              {/if}
            </span>
            {#if value.matchCutoff > 0 && !draggingCutoff}
              <button
                type="button"
                class="btn btn-sm btn-ghost cutoff-clear"
                onclick={() => updateRank({ matchCutoff: 0 })}
                title="Turn off highlight cutoff"
              >
                Off
              </button>
            {/if}
          </div>
        {:else}
          {@const rule = item.rule}
          {@const i = item.index}
          {@const meta = RULE_LABELS[rule.id]}
          {@const isDragging = dragIndex === i}
          {@const dropBefore =
            (dragIndex !== null && dropIndex === i && dragIndex > i) ||
            (draggingCutoff && dropCutoff === 0 && committedCutoff !== 0 && i === 0)}
          {@const enabledPos = enabledPositionAt(i)}
          {@const dropAfter =
            (dragIndex !== null && dropIndex === i && dragIndex < i) ||
            (draggingCutoff &&
              dropCutoff !== null &&
              dropCutoff > 0 &&
              dropCutoff !== committedCutoff &&
              enabledPos === dropCutoff)}
          {@const aboveCutoff = enabledPos > 0 && previewCutoff > 0 && enabledPos <= previewCutoff}
          <div
            class="rank-row"
            class:disabled={!rule.enabled}
            class:above-cutoff={aboveCutoff}
            class:is-dragging={isDragging}
            class:drop-before={dropBefore}
            class:drop-after={dropAfter}
          >
            <div class="rank-main">
              <button
                type="button"
                class="drag-handle"
                aria-label="Reorder {meta.title} (drag or use Up/Down arrow keys)"
                title="Drag to reorder"
                onpointerdown={(e) => handleHandlePointerDown(e, i)}
                onkeydown={(e) => handleHandleKeyDown(e, i)}
              >
                <GripVertical size={14} />
              </button>

              <label class="rank-toggle">
                <input
                  type="checkbox"
                  checked={rule.enabled}
                  onchange={() =>
                    updateRank({
                      rules: value.rules.map((r) =>
                        r.id === rule.id ? { ...r, enabled: !r.enabled } : r,
                      ),
                    })}
                />
                <span class="rank-info">
                  <span class="rank-title">{meta.title}</span>
                  <span class="rank-hint">{meta.hint}</span>
                </span>
              </label>
            </div>

            <div class="rank-controls">
              {#if rule.id === 'format'}
                <input
                  type="text"
                  class="field field-sm format-input"
                  value={value.formats}
                  oninput={(e) => updateRank({ formats: e.currentTarget.value })}
                  placeholder="flac, lossless"
                  aria-label="Preferred formats in priority order"
                  disabled={!rule.enabled}
                />
              {:else if rule.id === 'bitdepth'}
                <select
                  class="field field-sm depth-select"
                  value={value.bitDepth}
                  onchange={(e) =>
                    updateRank({ bitDepth: e.currentTarget.value as BitDepthPreference })}
                  aria-label="Preferred bit depth"
                  disabled={!rule.enabled}
                >
                  <option value="16">16-bit first</option>
                  <option value="24">24-bit first</option>
                </select>
              {/if}
            </div>
          </div>
        {/if}
      </div>
    {/each}
  </div>
</div>

<style>
  .rank-editor {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    min-width: 0;
  }

  .rank-editor.dragging-active {
    user-select: none;
  }

  .rank-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }

  .rank-head-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.2rem;
    flex-shrink: 0;
  }

  .rank-caption {
    font-size: 12px;
    color: var(--color-text-dim);
  }

  .rank-caption strong {
    color: var(--color-text-muted);
    font-weight: 600;
  }

  .rank-list {
    display: flex;
    flex-direction: column;
    border: 1px solid var(--color-border);
    border-radius: var(--radius-sm);
    overflow: hidden;
    background-color: var(--color-surface);
  }

  .rank-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.5rem 0.65rem;
    padding: 0.45rem 0.6rem 0.45rem 0.4rem;
    border-bottom: 1px solid var(--color-border);
    transition:
      background-color var(--dur-fast) var(--ease-out),
      opacity var(--dur-fast) var(--ease-out);
  }

  .rank-slot:last-child .rank-row {
    border-bottom: none;
  }

  .rank-row:hover {
    background-color: var(--color-surface-elevated);
  }

  .rank-row.disabled {
    opacity: 0.55;
  }

  .rank-row.above-cutoff {
    box-shadow: inset 2px 0 0 var(--color-accent);
  }

  .cutoff-header-active {
    color: var(--color-accent);
    background-color: var(--color-accent-soft);
  }

  .cutoff-divider {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.25rem 0.6rem 0.25rem 0.4rem;
    border-top: 1px dashed var(--color-accent-border-strong);
    border-bottom: 1px dashed var(--color-accent-border-strong);
    background-color: var(--color-accent-soft);
    color: var(--color-accent);
    font-size: 11px;
    font-weight: 500;
    transition:
      background-color var(--dur-fast) var(--ease-out),
      border-color var(--dur-fast) var(--ease-out),
      opacity var(--dur-fast) var(--ease-out);
  }

  .cutoff-divider.is-off {
    background-color: var(--color-surface-elevated);
    border-top: none;
    border-bottom: 1px dashed var(--color-border-strong);
    color: var(--color-text-dim);
  }

  .cutoff-divider.is-dragging {
    opacity: 0.4;
    background-color: var(--color-accent-soft);
  }

  .cutoff-handle {
    color: inherit;
    min-height: 1.35rem;
  }

  .cutoff-label {
    flex: 1;
    min-width: 0;
  }

  .cutoff-clear {
    font-size: 11px;
    padding: 0.1rem 0.4rem;
    min-height: 1.35rem;
  }

  .rank-row.is-dragging {
    opacity: 0.4;
    background-color: var(--color-accent-soft);
  }

  .rank-row.drop-before {
    box-shadow: inset 0 2px 0 var(--color-accent);
  }

  .rank-row.drop-after {
    box-shadow: inset 0 -2px 0 var(--color-accent);
  }

  .rank-row.above-cutoff.drop-before {
    box-shadow:
      inset 2px 0 0 var(--color-accent),
      inset 0 2px 0 var(--color-accent);
  }

  .rank-row.above-cutoff.drop-after {
    box-shadow:
      inset 2px 0 0 var(--color-accent),
      inset 0 -2px 0 var(--color-accent);
  }

  .rank-main {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    min-width: 0;
    flex: 1;
  }

  .drag-handle {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 1.75rem;
    min-height: 1.75rem;
    padding: 0.15rem 0.1rem;
    border: none;
    border-radius: var(--radius-xs);
    background: transparent;
    color: var(--color-text-dim);
    cursor: grab;
    touch-action: none;
    flex-shrink: 0;
  }

  .drag-handle:hover {
    color: var(--color-text-muted);
  }

  .dragging-active .drag-handle {
    cursor: grabbing;
  }

  .rank-toggle {
    display: flex;
    align-items: center;
    gap: 0.55rem;
    min-width: 0;
    flex: 1;
    cursor: pointer;
  }

  .rank-info {
    display: flex;
    flex-direction: column;
    gap: 0.08rem;
    min-width: 0;
  }

  .rank-title {
    font-size: 12.5px;
    font-weight: 500;
    color: var(--color-text);
  }

  .rank-hint {
    font-size: 11px;
    color: var(--color-text-dim);
  }

  .rank-controls {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    min-width: 0;
    max-width: 100%;
    flex-shrink: 1;
  }

  .format-input {
    width: 11rem;
    max-width: 100%;
  }

  .depth-select {
    width: 7.75rem;
    max-width: 100%;
  }
</style>
