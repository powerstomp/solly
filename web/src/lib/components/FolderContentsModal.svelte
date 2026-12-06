<script lang="ts">
  import { FolderDown, FolderOpen, LoaderCircle, RefreshCw, X } from '@lucide/svelte';
  import { SvelteSet } from 'svelte/reactivity';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import { isAbortError, unwrap } from '$lib/api/client';
  import { browseUserFolder, downloadBrowseFolder } from '$lib/api/generated/sdk.gen';
  import type { RemoteFileDto, SearchHitDto } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { formatAudioQuality, formatBytes, formatDuration } from '$lib/utils/format';

  interface Props {
    open: boolean;
    username: string;
    folderPath: string;
    preferredExts?: string[];
    fallbackFiles?: SearchHitDto[];
    onClose: () => void;
    onQueued?: (count: number) => void;
  }

  let {
    open,
    username,
    folderPath,
    preferredExts = [],
    fallbackFiles = [],
    onClose,
    onQueued,
  }: Props = $props();

  const AUDIO_EXTS = new Set([
    'flac',
    'wav',
    'alac',
    'aiff',
    'aif',
    'ape',
    'wv',
    'dsf',
    'dff',
    'mp3',
    'opus',
    'ogg',
    'oga',
    'aac',
    'm4a',
    'wma',
  ]);

  let dialogEl = $state<HTMLDialogElement | null>(null);
  let loading = $state(false);
  let queueing = $state(false);
  let loadError = $state('');
  let usingFallback = $state(false);
  let resolvedPath = $state('');
  let destSubdir = $state('');
  let files = $state<RemoteFileDto[]>([]);
  let reloadSeq = $state(0);

  const selectedNames = new SvelteSet<string>();

  function folderLeaf(dir: string): string {
    const parts = dir.split(/[\\/]/).filter(Boolean);
    return parts[parts.length - 1] ?? dir;
  }

  function applyDefaultSelection(list: RemoteFileDto[], prefExts: string[]): void {
    selectedNames.clear();
    const pref = new Set(prefExts.map((e) => e.trim().toLowerCase()).filter(Boolean));
    for (const f of list) {
      const ext = f.ext.toLowerCase();
      if (pref.size === 0 || !AUDIO_EXTS.has(ext) || pref.has(ext)) {
        selectedNames.add(f.name);
      }
    }
  }

  $effect(() => {
    const el = dialogEl;
    if (!el) return;
    if (open) {
      if (!el.open) {
        el.showModal();
      }
    } else if (el.open) {
      el.close();
    }
  });

  $effect(() => {
    if (!open || !username || !folderPath) {
      return;
    }
    const seq = reloadSeq;
    void seq;
    const ctrl = new AbortController();

    loading = true;
    loadError = '';
    usingFallback = false;
    resolvedPath = folderPath;
    destSubdir = '';
    files = [];
    selectedNames.clear();

    void (async () => {
      try {
        const res = await unwrap(
          browseUserFolder({
            path: { username },
            query: { path: folderPath },
            signal: ctrl.signal,
          }),
        );
        if (ctrl.signal.aborted) return;
        resolvedPath = res.path || folderPath;
        files = res.files ?? [];
        applyDefaultSelection(files, preferredExts);
      } catch (err) {
        if (ctrl.signal.aborted || isAbortError(err)) return;
        loadError = err instanceof Error ? err.message : 'Failed to load folder contents';
        if (fallbackFiles.length > 0) {
          usingFallback = true;
          files = fallbackFiles.map((h) => ({
            name: h.filename,
            ext: h.ext,
            size: h.size,
            duration: h.duration,
            bitrate: h.bitrate,
            sample_rate: h.sample_rate,
            bit_depth: h.bit_depth,
            is_vbr: h.is_vbr,
          }));
          applyDefaultSelection(files, preferredExts);
        }
      } finally {
        if (!ctrl.signal.aborted) {
          loading = false;
        }
      }
    })();

    return () => {
      ctrl.abort();
    };
  });

  let audioFormats = $derived.by(() => {
    const set = new SvelteSet<string>();
    for (const f of files) {
      const ext = f.ext.toLowerCase();
      if (AUDIO_EXTS.has(ext)) {
        set.add(ext);
      }
    }
    return Array.from(set).sort();
  });

  let selectedStats = $derived.by(() => {
    let count = 0;
    let bytes = 0;
    for (const f of files) {
      if (selectedNames.has(f.name)) {
        count += 1;
        bytes += f.size;
      }
    }
    return { count, bytes };
  });

  function toggleFile(name: string): void {
    if (selectedNames.has(name)) {
      selectedNames.delete(name);
    } else {
      selectedNames.add(name);
    }
  }

  function selectAll(): void {
    for (const f of files) {
      selectedNames.add(f.name);
    }
  }

  function selectNone(): void {
    selectedNames.clear();
  }

  function selectFormatOnly(extTarget: string): void {
    selectedNames.clear();
    for (const f of files) {
      const ext = f.ext.toLowerCase();
      if (!AUDIO_EXTS.has(ext) || ext === extTarget) {
        selectedNames.add(f.name);
      }
    }
  }

  function joinVirtPath(dir: string, filename: string): string {
    if (!dir) return filename;
    const sep = dir.includes('/') && !dir.includes('\\') ? '/' : '\\';
    return dir.endsWith(sep) ? `${dir}${filename}` : `${dir}${sep}${filename}`;
  }

  async function queueSelected(): Promise<void> {
    if (queueing || selectedStats.count === 0) return;
    queueing = true;
    try {
      const chosen = files.filter((f) => selectedNames.has(f.name));
      let queuedCount = 0;
      if (!usingFallback) {
        const res = await unwrap(
          downloadBrowseFolder({
            path: { username },
            body: {
              folder_path: resolvedPath || folderPath,
              recursive: false,
              files: chosen.map((f) => f.name),
              ...(destSubdir.trim() ? { dest_subdir: destSubdir.trim() } : {}),
            },
          }),
        );
        await transfersStore.refresh();
        queuedCount = (res.items ?? []).length;
      } else {
        for (const f of chosen) {
          const hit = fallbackFiles.find((h) => h.filename === f.name);
          await transfersStore.enqueue({
            username,
            virt_path: hit?.virt_path || joinVirtPath(resolvedPath || folderPath, f.name),
            size: f.size,
            ...(destSubdir.trim() ? { dest_subdir: destSubdir.trim() } : {}),
          });
          queuedCount += 1;
        }
      }
      toasts.success(
        `Queued ${queuedCount} file${queuedCount === 1 ? '' : 's'} from ${folderLeaf(resolvedPath || folderPath)}`,
      );
      onQueued?.(queuedCount);
      onClose();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Folder download failed');
    } finally {
      queueing = false;
    }
  }

  function handleBackdropClick(event: MouseEvent): void {
    if (event.target === dialogEl) {
      onClose();
    }
  }
</script>

<dialog
  bind:this={dialogEl}
  class="folder-dialog"
  aria-labelledby="folder-modal-title"
  oncancel={(e) => {
    e.preventDefault();
    onClose();
  }}
  onclick={handleBackdropClick}
>
  <div class="modal-card">
    <header class="modal-head">
      <div class="head-meta">
        <h2 id="folder-modal-title" class="modal-title">
          {folderLeaf(resolvedPath || folderPath)}
        </h2>
        <p class="path-sub" title={resolvedPath || folderPath}>
          <span class="peer-name">{username}</span> · {resolvedPath || folderPath}
        </p>
      </div>
      <div class="head-actions">
        <button
          type="button"
          class="btn btn-sm btn-ghost"
          title="Browse full shares for this peer"
          onclick={() => {
            onClose();
            router.navigate('browse', { user: username, path: resolvedPath || folderPath });
          }}
        >
          <FolderOpen size={13} />
          Full Browse
        </button>
        <button
          type="button"
          class="btn btn-sm btn-ghost btn-icon"
          title="Reload folder from peer"
          aria-label="Reload folder from peer"
          disabled={loading}
          onclick={() => (reloadSeq += 1)}
        >
          <span class:spin={loading}><RefreshCw size={13} /></span>
        </button>
        <button
          type="button"
          class="btn btn-sm btn-ghost btn-icon"
          title="Close"
          aria-label="Close"
          onclick={onClose}
        >
          <X size={14} />
        </button>
      </div>
    </header>

    {#if loading}
      <div class="loading-box">
        <span class="spin" aria-hidden="true"><LoaderCircle size={15} /></span>
        <span>Querying folder contents from {username}...</span>
      </div>
    {:else if loadError && !usingFallback}
      <div class="error-box">
        <p class="error-text">{loadError}</p>
        <button type="button" class="btn btn-sm" onclick={() => (reloadSeq += 1)}>
          <RefreshCw size={12} />
          Retry
        </button>
      </div>
    {:else}
      {#if usingFallback && loadError}
        <p class="warn-note">
          Live folder lookup failed ({loadError}); showing files returned by search.
        </p>
      {/if}

      {#if audioFormats.length > 1}
        <p class="warn-note">
          Mixed audio formats detected: <strong>{audioFormats.join(', ').toUpperCase()}</strong>.
          Pick one format below or check exact files.
        </p>
      {/if}

      <div class="select-bar">
        <div class="select-chips">
          <button type="button" class="btn btn-sm" onclick={selectAll}>All</button>
          <button type="button" class="btn btn-sm" onclick={selectNone}>None</button>
          {#if audioFormats.length > 1}
            {#each audioFormats as fmt (fmt)}
              <button
                type="button"
                class="btn btn-sm"
                onclick={() => selectFormatOnly(fmt)}
                title="Select {fmt.toUpperCase()} + companion files"
              >
                Only .{fmt}
              </button>
            {/each}
          {/if}
        </div>
        <span class="muted tabular-nums">
          {selectedStats.count}/{files.length} selected · {formatBytes(selectedStats.bytes)}
        </span>
      </div>

      <div class="files-scroll">
        {#if files.length === 0}
          <p class="muted pad">No files in folder.</p>
        {:else}
          <table class="folder-files-table">
            <tbody>
              {#each files as f (f.name)}
                {@const checked = selectedNames.has(f.name)}
                <tr class:unchecked={!checked} onclick={() => toggleFile(f.name)}>
                  <td class="col-chk">
                    <input
                      type="checkbox"
                      {checked}
                      aria-label="Select {f.name}"
                      onclick={(e) => e.stopPropagation()}
                      onchange={() => toggleFile(f.name)}
                    />
                  </td>
                  <td class="col-name" title={f.name}>
                    <span class="name-cell">
                      <FileTypeIcon ext={f.ext} name={f.name} />
                      <span class="file-text">{f.name}</span>
                    </span>
                  </td>
                  <td class="col-qual tabular-nums">{formatAudioQuality(f)}</td>
                  <td class="col-size tabular-nums">{formatBytes(f.size)}</td>
                  <td class="col-dur tabular-nums">{formatDuration(f.duration)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        {/if}
      </div>

      <div class="dest-row">
        <label class="dest-label">
          <span>Subfolder override (optional)</span>
          <input
            class="field field-sm"
            type="text"
            bind:value={destSubdir}
            placeholder="Use default download path template"
          />
        </label>
      </div>
    {/if}

    <footer class="modal-actions">
      <button type="button" class="btn" onclick={onClose}>Cancel</button>
      <button
        type="button"
        class="btn btn-primary"
        disabled={loading || queueing || selectedStats.count === 0}
        onclick={() => void queueSelected()}
      >
        {#if queueing}
          <span class="spin" aria-hidden="true"><LoaderCircle size={13} /></span>
          Queueing...
        {:else}
          <FolderDown size={13} />
          Download Selected ({selectedStats.count})
        {/if}
      </button>
    </footer>
  </div>
</dialog>

<style>
  .folder-dialog {
    margin: auto;
    padding: 0;
    border: none;
    background: transparent;
    color: inherit;
    max-width: min(44rem, calc(100vw - 2rem));
    width: 100%;
  }

  .folder-dialog::backdrop {
    background: rgb(0 0 0 / 0.6);
    backdrop-filter: blur(2px);
  }

  .modal-card {
    padding: 1.05rem;
    border-radius: 10px;
    border: 1px solid var(--color-border-strong);
    background-color: var(--color-surface);
    box-shadow: 0 20px 50px rgb(0 0 0 / 0.55);
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
    max-height: calc(100vh - 3rem);
  }

  .modal-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.75rem;
  }

  .head-meta {
    min-width: 0;
  }

  .modal-title {
    margin: 0;
    font-size: 15px;
    font-weight: 600;
    word-break: break-word;
  }

  .path-sub {
    margin: 0.2rem 0 0;
    font-size: 11.5px;
    color: var(--color-text-muted);
    word-break: break-all;
  }

  .peer-name {
    color: var(--color-text);
    font-weight: 500;
  }

  .head-actions {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    flex-shrink: 0;
  }

  .loading-box {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    padding: 1rem 0;
    color: var(--color-text-muted);
    font-size: 12.5px;
  }

  .error-box {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    padding: 0.65rem 0.75rem;
    border-radius: 7px;
    border: 1px solid color-mix(in srgb, var(--color-danger) 40%, transparent);
    background: color-mix(in srgb, var(--color-danger) 10%, transparent);
  }

  .error-text {
    margin: 0;
    color: var(--color-danger);
    font-size: 12.5px;
  }

  .warn-note {
    margin: 0;
    padding: 0.45rem 0.65rem;
    border-radius: 6px;
    font-size: 12px;
    background: color-mix(in srgb, var(--color-warning, #eab308) 12%, transparent);
    border: 1px solid color-mix(in srgb, var(--color-warning, #eab308) 35%, transparent);
  }

  .select-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    flex-wrap: wrap;
    font-size: 12px;
  }

  .select-chips {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    flex-wrap: wrap;
  }

  .files-scroll {
    flex: 1;
    min-height: 8rem;
    max-height: 22rem;
    overflow: auto;
    border: 1px solid var(--color-border);
    border-radius: 7px;
    background: var(--color-bg);
  }

  .folder-files-table {
    width: 100%;
    border-collapse: collapse;
    font-size: 12px;
  }

  .folder-files-table tr {
    cursor: pointer;
    border-bottom: 1px solid var(--color-border);
  }

  .folder-files-table tr:last-child {
    border-bottom: none;
  }

  .folder-files-table tr:hover {
    background: color-mix(in srgb, var(--color-surface-elevated) 65%, transparent);
  }

  .folder-files-table tr.unchecked {
    opacity: 0.55;
  }

  .folder-files-table td {
    padding: 0.35rem 0.5rem;
    white-space: nowrap;
  }

  .col-chk {
    width: 1.8rem;
    text-align: center;
  }

  .col-name {
    white-space: normal;
    word-break: break-word;
    width: 100%;
  }

  .name-cell {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
  }

  .col-qual,
  .col-size,
  .col-dur {
    color: var(--color-text-muted);
    text-align: right;
  }

  .dest-label {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    font-size: 11.5px;
    color: var(--color-text-muted);
  }

  .modal-actions {
    display: flex;
    justify-content: flex-end;
    gap: 0.5rem;
    border-top: 1px solid var(--color-border);
    padding-top: 0.65rem;
  }

  .pad {
    padding: 0.85rem;
    margin: 0;
  }
</style>
