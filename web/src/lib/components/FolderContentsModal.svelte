<script lang="ts">
  import { untrack } from 'svelte';
  import { resource, watch } from 'runed';
  import { SvelteSet } from 'svelte/reactivity';
  import { FolderDown, FolderOpen, LoaderCircle, RefreshCw, X } from '@lucide/svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import ModalDialog from '$lib/components/ModalDialog.svelte';
  import { unwrap } from '$lib/api/client';
  import { browseUserFolder, downloadBrowseFolder } from '$lib/api/generated/sdk.gen';
  import type { RemoteFileDto, SearchHitDto } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { folderLeaf, formatAudioQuality, formatBytes, formatDuration } from '$lib/utils/format';

  interface Props {
    open: boolean;
    username: string;
    folderPath: string;
    preferredExts?: string[];
    fallbackFiles?: SearchHitDto[];
    onClose: () => void;
    onQueued?: (count: number) => void;
  }

  const AUDIO_EXTS = new Set([
    'flac',
    'wav',
    'aiff',
    'aif',
    'alac',
    'ape',
    'wv',
    'dsf',
    'dff',
    'mp3',
    'ogg',
    'opus',
    'aac',
    'm4a',
    'wma',
  ]);

  function leafName(path: string): string {
    const clean = path.replace(/[\\/]+$/, '');
    return folderLeaf(clean) || clean || '(root)';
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

  let queueing = $state(false);
  let destSubdir = $state('');
  let reloadSeq = $state(0);

  const selectedNames = new SvelteSet<string>();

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

  interface FolderLoadState {
    resolvedPath: string;
    files: RemoteFileDto[];
    loadError: string;
    usingFallback: boolean;
  }

  const folderRes = resource(
    () => (open && username && folderPath ? { username, folderPath, reloadSeq } : null),
    async (req, _prev, { signal }): Promise<FolderLoadState> => {
      if (!req) {
        return { resolvedPath: '', files: [], loadError: '', usingFallback: false };
      }
      try {
        const res = await unwrap(
          browseUserFolder({
            path: { username: req.username },
            query: { path: req.folderPath },
            signal,
          }),
        );
        return {
          resolvedPath: res.path || req.folderPath,
          files: res.files ?? [],
          loadError: '',
          usingFallback: false,
        };
      } catch (err) {
        const msg = err instanceof Error ? err.message : 'Failed to load folder contents';
        const fb = untrack(() => fallbackFiles);
        if (fb.length > 0) {
          return {
            resolvedPath: req.folderPath,
            files: fb.map((h) => ({
              name: h.filename,
              ext: h.ext,
              size: h.size,
              duration: h.duration,
              bitrate: h.bitrate,
              sample_rate: h.sample_rate,
              bit_depth: h.bit_depth,
              is_vbr: h.is_vbr,
            })),
            loadError: msg,
            usingFallback: true,
          };
        }
        return {
          resolvedPath: req.folderPath,
          files: [],
          loadError: msg,
          usingFallback: false,
        };
      }
    },
    {
      initialValue: { resolvedPath: '', files: [], loadError: '', usingFallback: false },
    },
  );

  watch(
    () => [open, username, folderPath, reloadSeq] as const,
    ([isOpen]) => {
      if (isOpen) {
        destSubdir = '';
        selectedNames.clear();
      }
    },
  );

  watch(
    () => folderRes.current.files,
    (nextFiles) => {
      if (nextFiles.length > 0) {
        applyDefaultSelection(
          nextFiles,
          untrack(() => preferredExts),
        );
      } else {
        selectedNames.clear();
      }
    },
    { lazy: true },
  );

  let loading = $derived(folderRes.loading);
  let resolvedPath = $derived(folderRes.current.resolvedPath || folderPath);
  let files = $derived(folderRes.current.files);
  let loadError = $derived(folderRes.current.loadError);
  let usingFallback = $derived(folderRes.current.usingFallback);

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
              folder_path: resolvedPath,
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
            virt_path: hit?.virt_path || joinVirtPath(resolvedPath, f.name),
            size: f.size,
            ...(destSubdir.trim() ? { dest_subdir: destSubdir.trim() } : {}),
          });
          queuedCount += 1;
        }
      }
      toasts.success(
        `Queued ${queuedCount} file${queuedCount === 1 ? '' : 's'} from ${leafName(resolvedPath)}`,
      );
      onQueued?.(queuedCount);
      onClose();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Folder download failed');
    } finally {
      queueing = false;
    }
  }
</script>

<ModalDialog
  {open}
  labelledBy="folder-modal-title"
  maxWidth="min(44rem, calc(100vw - 1.5rem))"
  {onClose}
>
  <header class="modal-head">
    <div class="head-meta">
      <h2 id="folder-modal-title" class="modal-title">
        {leafName(resolvedPath)}
      </h2>
      <p class="path-sub" title={resolvedPath}>
        <span class="peer-name">{username}</span> · {resolvedPath}
      </p>
    </div>
    <div class="head-actions">
      <button
        type="button"
        class="btn btn-sm btn-ghost"
        title="Browse full shares for this peer"
        onclick={() => {
          onClose();
          router.navigate('browse', { user: username, path: resolvedPath });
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
    <div class="error-box" role="alert">
      <p class="modal-error">{loadError}</p>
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
        Mixed audio formats detected: <strong>{audioFormats.join(', ').toUpperCase()}</strong>. Pick
        one format below or check exact files.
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
              <tr class:unchecked={!checked}>
                <td class="col-chk">
                  <input
                    type="checkbox"
                    {checked}
                    aria-label="Select {f.name}"
                    onchange={() => toggleFile(f.name)}
                  />
                </td>
                <td class="col-name" title={f.name}>
                  <button type="button" class="name-toggle" onclick={() => toggleFile(f.name)}>
                    <span class="name-cell">
                      <FileTypeIcon ext={f.ext} name={f.name} />
                      <span class="file-text">{f.name}</span>
                    </span>
                  </button>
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
      <label class="fg">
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

  {#snippet footer()}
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
  {/snippet}
</ModalDialog>

<style>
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
    border-radius: var(--radius-md);
    border: 1px solid var(--color-danger-border);
    background: var(--color-danger-soft);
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
    border-radius: var(--radius-md);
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
    padding: 0.42rem 0.5rem;
    white-space: nowrap;
  }

  .col-chk {
    width: 2rem;
    text-align: center;
  }

  .col-name {
    white-space: normal;
    word-break: break-word;
    width: 100%;
  }

  .name-toggle {
    display: flex;
    width: 100%;
    padding: 0;
    border: none;
    background: transparent;
    color: inherit;
    text-align: left;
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

  .pad {
    padding: 0.85rem;
    margin: 0;
  }

  @media (max-width: 600px) {
    .col-qual,
    .col-dur {
      display: none;
    }
  }
</style>
