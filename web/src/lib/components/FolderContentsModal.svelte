<script lang="ts">
  import { untrack } from 'svelte';
  import { resource, watch } from 'runed';
  import { SvelteSet } from 'svelte/reactivity';
  import FolderDown from '@lucide/svelte/icons/folder-down';
  import FolderOpen from '@lucide/svelte/icons/folder-open';
  import FolderPlus from '@lucide/svelte/icons/folder-plus';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import RefreshCw from '@lucide/svelte/icons/refresh-cw';
  import X from '@lucide/svelte/icons/x';
  import FilenameText from '$lib/components/FilenameText.svelte';
  import FileTypeIcon from '$lib/components/FileTypeIcon.svelte';
  import ModalDialog from '$lib/components/ModalDialog.svelte';
  import { unwrap } from '$lib/api/client';
  import {
    browseUserChildren,
    browseUserFolder,
    downloadBrowseFolder,
  } from '$lib/api/generated/sdk.gen';
  import type {
    RemoteFileDto,
    SearchFolderFileDto,
    SearchFolderGroupDto,
  } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { relativeSubfolderPath } from '$lib/stores/searchFolderTree';
  import { toasts } from '$lib/stores/toast.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { folderLeaf, formatAudioQuality, formatBytes, formatDuration } from '$lib/utils/format';
  import { joinVirtPath } from '$lib/utils/path';

  interface Props {
    open: boolean;
    username: string;
    folderPath: string;
    preferredExts?: string[];
    fallbackFiles?: SearchFolderFileDto[];
    childFolders?: SearchFolderGroupDto[];
    initialDestSubdir?: string;
    onClose: () => void;
    onQueued?: (count: number) => void;
  }

  interface FolderSection {
    path: string;
    relativePath: string;
    isRoot: boolean;
    files: RemoteFileDto[];
    fallbackHits: SearchFolderFileDto[];
    usingFallback: boolean;
    loadError: string;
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
    childFolders = [],
    initialDestSubdir = '',
    onClose,
    onQueued,
  }: Props = $props();

  let queueing = $state(false);
  let loadingChildren = $state(false);
  let loadedFullChildren = $state(false);
  let extraSections = $state.raw<FolderSection[]>([]);
  let destSubdir = $state('');
  let reloadSeq = $state(0);

  const selectedKeys = new SvelteSet<string>();

  function selKey(sectionPath: string, filename: string): string {
    return `${sectionPath}\0${filename}`;
  }

  function hitsToRemoteFiles(hits: SearchFolderFileDto[]): RemoteFileDto[] {
    return hits.map((h) => ({
      filename: h.filename,
      ext: h.ext,
      size: h.size,
      duration: h.duration ?? 0,
      bitrate: h.bitrate ?? 0,
      sample_rate: h.sample_rate ?? 0,
      bit_depth: h.bit_depth ?? 0,
      is_vbr: h.is_vbr ?? false,
    }));
  }

  function applyDefaultSelection(list: FolderSection[], prefExts: string[]): void {
    selectedKeys.clear();
    const pref = new Set(prefExts.map((e) => e.trim().toLowerCase()).filter(Boolean));
    for (const sec of list) {
      for (const f of sec.files) {
        const ext = f.ext.toLowerCase();
        if (pref.size === 0 || !AUDIO_EXTS.has(ext) || pref.has(ext)) {
          selectedKeys.add(selKey(sec.path, f.filename));
        }
      }
    }
  }

  interface FolderLoadState {
    resolvedPath: string;
    sections: FolderSection[];
    loadError: string;
  }

  async function fetchOneFolderSection(
    user: string,
    path: string,
    relativePath: string,
    isRoot: boolean,
    fbHits: SearchFolderFileDto[],
    signal?: AbortSignal,
  ): Promise<FolderSection> {
    try {
      const res = await unwrap(
        browseUserFolder({
          path: { username: user },
          query: { dir: path },
          signal,
        }),
      );
      return {
        path: res.dir || path,
        relativePath,
        isRoot,
        files: res.files ?? [],
        fallbackHits: fbHits,
        usingFallback: false,
        loadError: '',
      };
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to load folder contents';
      if (fbHits.length > 0) {
        return {
          path,
          relativePath,
          isRoot,
          files: hitsToRemoteFiles(fbHits),
          fallbackHits: fbHits,
          usingFallback: true,
          loadError: msg,
        };
      }
      return {
        path,
        relativePath,
        isRoot,
        files: [],
        fallbackHits: fbHits,
        usingFallback: false,
        loadError: msg,
      };
    }
  }

  const folderRes = resource(
    () => (open && username && folderPath ? { username, folderPath, reloadSeq } : null),
    async (req, _prev, { signal }): Promise<FolderLoadState> => {
      if (!req) {
        return { resolvedPath: '', sections: [], loadError: '' };
      }
      const rootFb = untrack(() => fallbackFiles);
      const children = untrack(() => childFolders);
      const rootPromise = fetchOneFolderSection(
        req.username,
        req.folderPath,
        '',
        true,
        rootFb,
        signal,
      );
      const childPromises = children
        .slice(0, 12)
        .map((cf) =>
          fetchOneFolderSection(
            req.username,
            cf.dir,
            relativeSubfolderPath(req.folderPath, cf.dir) || leafName(cf.dir),
            false,
            cf.files ?? [],
            signal,
          ),
        );

      const [rootSec, ...childSecs] = await Promise.all([rootPromise, ...childPromises]);
      const validChildren = childSecs.filter((s) => s.files.length > 0);
      const resolvedRoot = rootSec.path || req.folderPath;
      const sections = [rootSec, ...validChildren];
      const rootErr = rootSec.files.length === 0 ? rootSec.loadError : '';
      return {
        resolvedPath: resolvedRoot,
        sections,
        loadError: rootErr,
      };
    },
    {
      initialValue: { resolvedPath: '', sections: [], loadError: '' },
    },
  );

  watch(
    () => [open, username, folderPath, reloadSeq] as const,
    ([isOpen]) => {
      if (isOpen) {
        destSubdir = untrack(() => initialDestSubdir);
        extraSections = [];
        loadedFullChildren = false;
        selectedKeys.clear();
      }
    },
  );

  watch(
    () => folderRes.current.sections,
    (nextSections) => {
      if (nextSections.length > 0) {
        applyDefaultSelection(
          nextSections,
          untrack(() => preferredExts),
        );
      } else {
        selectedKeys.clear();
      }
    },
    { lazy: true },
  );

  let loading = $derived(folderRes.loading);
  let resolvedPath = $derived(folderRes.current.resolvedPath || folderPath);
  let sections = $derived.by(() => {
    const base = folderRes.current.sections;
    if (extraSections.length === 0) return base;
    const seen = new Set(base.map((s) => s.path.toLowerCase()));
    return [...base, ...extraSections.filter((s) => !seen.has(s.path.toLowerCase()))];
  });
  let rootSection = $derived(sections.find((s) => s.isRoot));
  let allFiles = $derived(sections.flatMap((s) => s.files));
  let loadError = $derived(folderRes.current.loadError);
  let rootSectionErr = $derived(rootSection?.usingFallback ? rootSection.loadError : '');

  let audioFormats = $derived.by(() => {
    const set = new SvelteSet<string>();
    for (const f of allFiles) {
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
    for (const sec of sections) {
      for (const f of sec.files) {
        if (selectedKeys.has(selKey(sec.path, f.filename))) {
          count += 1;
          bytes += f.size;
        }
      }
    }
    return { count, bytes };
  });

  function toggleFile(secPath: string, name: string): void {
    const k = selKey(secPath, name);
    if (selectedKeys.has(k)) {
      selectedKeys.delete(k);
    } else {
      selectedKeys.add(k);
    }
  }

  function isSectionSelected(sec: FolderSection): boolean {
    return (
      sec.files.length > 0 && sec.files.every((f) => selectedKeys.has(selKey(sec.path, f.filename)))
    );
  }

  function toggleSection(sec: FolderSection): void {
    const allChecked = isSectionSelected(sec);
    for (const f of sec.files) {
      const k = selKey(sec.path, f.filename);
      if (allChecked) selectedKeys.delete(k);
      else selectedKeys.add(k);
    }
  }

  function selectAll(): void {
    for (const sec of sections) {
      for (const f of sec.files) {
        selectedKeys.add(selKey(sec.path, f.filename));
      }
    }
  }

  function selectNone(): void {
    selectedKeys.clear();
  }

  function selectFormatOnly(extTarget: string): void {
    selectedKeys.clear();
    for (const sec of sections) {
      for (const f of sec.files) {
        const ext = f.ext.toLowerCase();
        if (!AUDIO_EXTS.has(ext) || ext === extTarget) {
          selectedKeys.add(selKey(sec.path, f.filename));
        }
      }
    }
  }

  async function loadAllSubfolders(): Promise<void> {
    if (loadingChildren || !username || !resolvedPath) return;
    loadingChildren = true;
    try {
      const res = await unwrap(
        browseUserChildren({
          path: { username },
          query: { dir: resolvedPath },
        }),
      );
      const seen = new Set(sections.map((s) => s.path.toLowerCase()));
      const candidates = (res.subfolders ?? []).filter((p) => p && !seen.has(p.toLowerCase()));
      const fetched = await Promise.all(
        candidates
          .slice(0, 20)
          .map((subPath) =>
            fetchOneFolderSection(
              username,
              subPath,
              relativeSubfolderPath(resolvedPath, subPath) || leafName(subPath),
              false,
              [],
            ),
          ),
      );
      const added = fetched.filter((s) => s.files.length > 0);
      if (added.length > 0) {
        const pref = new Set(preferredExts.map((e) => e.trim().toLowerCase()).filter(Boolean));
        for (const sec of added) {
          for (const f of sec.files) {
            const ext = f.ext.toLowerCase();
            if (pref.size === 0 || !AUDIO_EXTS.has(ext) || pref.has(ext)) {
              selectedKeys.add(selKey(sec.path, f.filename));
            }
          }
        }
        extraSections = [...extraSections, ...added];
      }
      loadedFullChildren = true;
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to browse subfolders');
    } finally {
      loadingChildren = false;
    }
  }

  function sectionDestSubdir(sec: FolderSection): string | undefined {
    const manual = destSubdir.trim().replaceAll('\\', '/').replace(/\/+$/, '');
    if (sec.isRoot) {
      return manual || undefined;
    }
    const rootFolder = manual || leafName(resolvedPath);
    const rel = sec.relativePath.replaceAll('\\', '/').replace(/^\/+|\/+$/g, '');
    if (!rootFolder) return rel || undefined;
    return rel ? `${rootFolder}/${rel}` : rootFolder;
  }

  function destPreviewText(): string {
    const manual = destSubdir.trim().replaceAll('\\', '/').replace(/\/+$/, '');
    const rootName = manual || leafName(resolvedPath);
    const childSecs = sections.filter(
      (s) => !s.isRoot && s.files.some((f) => selectedKeys.has(selKey(s.path, f.filename))),
    );
    if (childSecs.length === 0) {
      return manual ? `Saves into ${manual}/` : 'Saves using default download path template';
    }
    const previewParts = childSecs.slice(0, 2).map((s) => `${rootName}/${s.relativePath}/`);
    const suffix = childSecs.length > 2 ? ` (+${childSecs.length - 2} more)` : '';
    return `Saves into ${rootName}/ and ${previewParts.join(', ')}${suffix}`;
  }

  async function queueSelected(): Promise<void> {
    if (queueing || selectedStats.count === 0) return;
    queueing = true;
    try {
      let queuedCount = 0;
      const fallbackReqs: Array<{
        username: string;
        virt_path: string;
        size: number;
        dest_subdir?: string;
      }> = [];
      let partialError = '';

      for (const sec of sections) {
        const chosen = sec.files.filter((f) => selectedKeys.has(selKey(sec.path, f.filename)));
        if (chosen.length === 0) continue;
        const secDest = sectionDestSubdir(sec);
        if (!sec.usingFallback) {
          try {
            const res = await unwrap(
              downloadBrowseFolder({
                path: { username },
                body: {
                  dir: sec.path,
                  recursive: false,
                  files: chosen.map((f) => f.filename),
                  ...(secDest ? { dest_subdir: secDest } : {}),
                },
              }),
            );
            queuedCount += (res.items ?? []).length;
          } catch (err) {
            partialError = err instanceof Error ? err.message : 'Folder download failed';
          }
        } else {
          for (const f of chosen) {
            const hit = sec.fallbackHits.find((h) => h.filename === f.filename);
            fallbackReqs.push({
              username,
              virt_path: hit?.virt_path || joinVirtPath(sec.path, f.filename),
              size: f.size,
              ...(secDest ? { dest_subdir: secDest } : {}),
            });
          }
        }
      }

      if (fallbackReqs.length > 0) {
        queuedCount += await transfersStore.enqueueBatch(fallbackReqs, leafName(resolvedPath));
      } else if (queuedCount > 0) {
        await transfersStore.refreshDirection('download');
        toasts.success(
          `Queued ${queuedCount} file${queuedCount === 1 ? '' : 's'} from ${leafName(resolvedPath)}`,
        );
      }

      if (partialError) {
        toasts.error(
          queuedCount > 0
            ? `Queued ${queuedCount} files, but a folder failed: ${partialError}`
            : partialError,
        );
        return;
      }
      if (queuedCount > 0) {
        onQueued?.(queuedCount);
        onClose();
      }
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
  {:else if loadError && allFiles.length === 0}
    <div class="error-box" role="alert">
      <p class="modal-error">{loadError}</p>
      <button type="button" class="btn btn-sm" onclick={() => (reloadSeq += 1)}>
        <RefreshCw size={12} />
        Retry
      </button>
    </div>
  {:else}
    {#if rootSectionErr}
      <p class="warn-note">
        Live folder lookup failed ({rootSectionErr}); showing files returned by search.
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
        {#if !loadedFullChildren}
          <button
            type="button"
            class="btn btn-sm btn-ghost"
            disabled={loadingChildren}
            title="Fetch full peer share tree to discover any additional subfolders"
            onclick={() => void loadAllSubfolders()}
          >
            {#if loadingChildren}
              <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
              Loading subfolders...
            {:else}
              <FolderPlus size={12} />
              Load subfolders
            {/if}
          </button>
        {/if}
      </div>
      <span class="muted tabular-nums">
        {selectedStats.count}/{allFiles.length} selected · {formatBytes(selectedStats.bytes)}
      </span>
    </div>

    <div class="files-scroll">
      {#if allFiles.length === 0}
        <p class="muted pad">No files in folder.</p>
      {:else}
        <table class="folder-files-table">
          <tbody>
            {#each sections as sec (sec.path)}
              {#if sections.length > 1 && sec.files.length > 0}
                <tr class="section-row">
                  <td class="col-chk">
                    <input
                      type="checkbox"
                      checked={isSectionSelected(sec)}
                      aria-label="Select all in {sec.isRoot
                        ? leafName(sec.path)
                        : sec.relativePath}"
                      onchange={() => toggleSection(sec)}
                    />
                  </td>
                  <td colspan="4">
                    <div class="section-cell">
                      <span class="section-title">
                        {sec.isRoot ? leafName(sec.path) : `↳ ${sec.relativePath}`}
                      </span>
                      <span class="section-dest muted">
                        → {sectionDestSubdir(sec) || leafName(resolvedPath)}/
                      </span>
                    </div>
                  </td>
                </tr>
              {/if}
              {#each sec.files as f (selKey(sec.path, f.filename))}
                {@const checked = selectedKeys.has(selKey(sec.path, f.filename))}
                <tr class:unchecked={!checked}>
                  <td class="col-chk">
                    <input
                      type="checkbox"
                      {checked}
                      aria-label="Select {f.filename}"
                      onchange={() => toggleFile(sec.path, f.filename)}
                    />
                  </td>
                  <td class="col-name" title={f.filename}>
                    <button
                      type="button"
                      class="name-toggle"
                      onclick={() => toggleFile(sec.path, f.filename)}
                    >
                      <span class="name-cell">
                        <FileTypeIcon ext={f.ext} name={f.filename} />
                        <FilenameText name={f.filename} class="file-text" />
                      </span>
                    </button>
                  </td>
                  <td class="col-qual tabular-nums">{formatAudioQuality(f)}</td>
                  <td class="col-size tabular-nums">{formatBytes(f.size)}</td>
                  <td class="col-dur tabular-nums">{formatDuration(f.duration)}</td>
                </tr>
              {/each}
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
      <p class="dest-preview muted">{destPreviewText()}</p>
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

  .section-row {
    background-color: var(--color-surface);
  }

  .section-cell {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    font-size: 11.5px;
  }

  .section-title {
    font-weight: 600;
    color: var(--color-text);
  }

  .section-dest {
    font-family: var(--font-mono);
    font-size: 11px;
  }

  .dest-preview {
    margin: 0.25rem 0 0;
    font-size: 11.5px;
  }

  @media (max-width: 600px) {
    .col-qual,
    .col-dur {
      display: none;
    }
  }
</style>
