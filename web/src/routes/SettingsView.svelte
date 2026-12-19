<script lang="ts">
  import { onDestroy } from 'svelte';
  import { resource, TextareaAutosize, watch } from 'runed';
  import HardDrive from '@lucide/svelte/icons/hard-drive';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
  import Save from '@lucide/svelte/icons/save';
  import Trash2 from '@lucide/svelte/icons/trash-2';
  import Upload from '@lucide/svelte/icons/upload';
  import User from '@lucide/svelte/icons/user';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import RankingEditor from '$lib/components/RankingEditor.svelte';
  import { unwrap } from '$lib/api/client';
  import { getConfig, patchConfig } from '$lib/api/generated/sdk.gen';
  import type { ConfigPatchRequest, ConfigView } from '$lib/api/generated/types.gen';
  import { auth } from '$lib/stores/auth.svelte';
  import { uiPrefs } from '$lib/stores/preferences.svelte';
  import {
    createDefaultRankConfig,
    parseRankSpec,
    serializeRankSpec,
    type SearchRankConfig,
  } from '$lib/stores/rankHelpers';
  import { router } from '$lib/stores/router.svelte';
  import { daemonStatus } from '$lib/stores/status.svelte';
  import { toasts } from '$lib/stores/toast.svelte';

  const DOWNLOAD_PRESETS = [
    ['Folder per download', '{{if .Folder}}{{.Folder}}/{{end}}{{.File}}'],
    ['Peer / Folder', '{{.User}}/{{if .Folder}}{{.Folder}}/{{end}}{{.File}}'],
    ['Peer only', '{{.User}}/{{.File}}'],
    ['Full remote tree', '{{if .Tree}}{{.Tree}}/{{end}}{{.File}}'],
    ['Peer / Full tree', '{{.User}}/{{if .Tree}}{{.Tree}}/{{end}}{{.File}}'],
    ['Flat', '{{.File}}'],
  ] as const;

  let draft = $state<ConfigView | null>(null);
  let rankDraft = $state<SearchRankConfig>(createDefaultRankConfig());
  let passwordDraft = $state('');
  let clearPassword = $state(false);
  let autoJoinText = $state('');
  let originsText = $state('');
  let descEl = $state<HTMLTextAreaElement | undefined>();
  let picInputEl = $state<HTMLInputElement | undefined>();
  let picUrl = $state('');
  let picBusy = $state(false);
  let saving = $state(false);

  function clearPicUrl(): void {
    if (picUrl) {
      URL.revokeObjectURL(picUrl);
      picUrl = '';
    }
  }

  async function loadOwnPicture(): Promise<void> {
    clearPicUrl();
    if (!draft?.user_info_picture) return;
    try {
      const headers: Record<string, string> = {};
      if (auth.token.trim()) headers['Authorization'] = `Bearer ${auth.token.trim()}`;
      const res = await fetch('/api/v1/config/picture', { headers });
      if (!res.ok) return;
      const blob = await res.blob();
      picUrl = URL.createObjectURL(blob);
    } catch {
      // Optional preview; missing picture is fine.
    }
  }

  async function handlePictureUpload(event: Event): Promise<void> {
    const input = event.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    input.value = '';
    if (!file || picBusy) return;
    picBusy = true;
    try {
      const headers: Record<string, string> = {
        'Content-Type': file.type || 'application/octet-stream',
      };
      if (auth.token.trim()) headers['Authorization'] = `Bearer ${auth.token.trim()}`;
      const res = await fetch('/api/v1/config/picture', {
        method: 'POST',
        headers,
        body: file,
      });
      if (!res.ok) {
        const body = (await res.json().catch(() => null)) as {
          detail?: string;
          title?: string;
        } | null;
        throw new Error(body?.detail || body?.title || `Upload failed (${res.status})`);
      }
      const updated = (await res.json()) as ConfigView;
      configRes.mutate(updated);
      if (draft) draft.user_info_picture = updated.user_info_picture;
      await loadOwnPicture();
      toasts.success('Profile picture updated (resized & metadata stripped)');
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to upload profile picture');
    } finally {
      picBusy = false;
    }
  }

  async function handleRemovePicture(): Promise<void> {
    if (picBusy) return;
    picBusy = true;
    try {
      const headers: Record<string, string> = {};
      if (auth.token.trim()) headers['Authorization'] = `Bearer ${auth.token.trim()}`;
      const res = await fetch('/api/v1/config/picture', {
        method: 'DELETE',
        headers,
      });
      if (!res.ok) {
        const body = (await res.json().catch(() => null)) as {
          detail?: string;
          title?: string;
        } | null;
        throw new Error(body?.detail || body?.title || `Delete failed (${res.status})`);
      }
      const updated = (await res.json()) as ConfigView;
      configRes.mutate(updated);
      if (draft) draft.user_info_picture = updated.user_info_picture;
      clearPicUrl();
      toasts.success('Profile picture removed');
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to remove profile picture');
    } finally {
      picBusy = false;
    }
  }

  new TextareaAutosize({
    element: () => descEl,
    input: () => draft?.user_info_description ?? '',
    maxHeight: 220,
  });

  onDestroy(() => {
    clearPicUrl();
  });

  function hydrate(cfg: ConfigView): void {
    draft = structuredClone(cfg);
    rankDraft = parseRankSpec(cfg.search_rank_spec ?? '', cfg.search_rank_cutoff ?? 1);
    passwordDraft = '';
    clearPassword = false;
    autoJoinText = (cfg.auto_join_rooms ?? []).join(', ');
    originsText = (cfg.allowed_origins ?? []).join(', ');
    void loadOwnPicture();
  }

  const configRes = resource(
    () => null,
    async (_v, _prev, { signal }) => {
      const cfg = await unwrap(getConfig({ signal }));
      hydrate(cfg);
      return cfg;
    },
    { once: true },
  );

  watch(
    () => configRes.error,
    (err) => {
      if (err) {
        toasts.error(err instanceof Error ? err.message : 'Failed to load config');
      }
    },
  );

  function splitCommaList(raw: string): string[] {
    return raw
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
  }

  async function handleSave(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (!draft) return;
    saving = true;
    try {
      const patch: ConfigPatchRequest = {
        server_addr: draft.server_addr,
        username: draft.username,
        listen_port: Number(draft.listen_port),
        http_listen_addr: draft.http_listen_addr,
        http_auth_token: draft.http_auth_token ?? '',
        allowed_origins: splitCommaList(originsText),
        data_dir: draft.data_dir,
        download_dir: draft.download_dir,
        incomplete_dir: draft.incomplete_dir,
        max_search_results: Number(draft.max_search_results),
        min_search_chars: Number(draft.min_search_chars),
        upload_slots: Number(draft.upload_slots),
        max_download_speed_kbps: Number(draft.max_download_speed_kbps),
        max_upload_speed_kbps: Number(draft.max_upload_speed_kbps),
        max_queue_size: Number(draft.max_queue_size),
        max_user_queue_files: Number(draft.max_user_queue_files),
        max_peers: Number(draft.max_peers),
        max_browse_frame_mb: Number(draft.max_browse_frame_mb),
        max_browse_decompressed_mb: Number(draft.max_browse_decompressed_mb),
        transfer_idle_timeout_sec: Number(draft.transfer_idle_timeout_sec),
        prefer_buddies: draft.prefer_buddies,
        buddies_no_limits: draft.buddies_no_limits,
        download_path_template: draft.download_path_template,
        search_rank_spec: serializeRankSpec(rankDraft),
        search_rank_cutoff: rankDraft.matchCutoff,
        auto_buddy_on_download: draft.auto_buddy_on_download,
        auto_buddy_note: draft.auto_buddy_note ?? '',
        auto_connect: draft.auto_connect,
        auto_join_rooms: splitCommaList(autoJoinText),
        user_info_description: draft.user_info_description ?? '',
      };

      if (clearPassword) {
        patch.clear_password = true;
      } else if (passwordDraft) {
        patch.password = passwordDraft;
      }

      const updated = await unwrap(patchConfig({ body: patch }));
      configRes.mutate(updated);
      hydrate(updated);
      uiPrefs.syncFromDaemon(updated);
      await daemonStatus.refresh();
      toasts.success('Configuration saved & applied');
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to save config');
    } finally {
      saving = false;
    }
  }
</script>

{#snippet displayFieldset()}
  <fieldset class="panel sec">
    <legend>
      Display
      <span class="badge">Saved in browser</span>
    </legend>

    <div class="grid-3">
      <div class="fg">
        <span>Theme</span>
        <div class="seg-group" role="group" aria-label="Color theme">
          <button
            type="button"
            class="seg-btn"
            class:active={uiPrefs.theme === 'dark'}
            onclick={() => uiPrefs.setTheme('dark')}
          >
            Dark
          </button>
          <button
            type="button"
            class="seg-btn"
            class:active={uiPrefs.theme === 'light'}
            onclick={() => uiPrefs.setTheme('light')}
          >
            Light
          </button>
          <button
            type="button"
            class="seg-btn"
            class:active={uiPrefs.theme === 'system'}
            onclick={() => uiPrefs.setTheme('system')}
          >
            System
          </button>
        </div>
      </div>

      <div class="fg">
        <span>Search Results Layout</span>
        <div class="seg-group" role="group" aria-label="Search results display layout">
          <button
            type="button"
            class="seg-btn"
            class:active={uiPrefs.searchLayout === 'grouped'}
            onclick={() => uiPrefs.setSearchLayout('grouped')}
          >
            Grouped
          </button>
          <button
            type="button"
            class="seg-btn"
            class:active={uiPrefs.searchLayout === 'flat'}
            onclick={() => uiPrefs.setSearchLayout('flat')}
          >
            Flat
          </button>
        </div>
      </div>

      <div class="fg">
        <span>Transfers Layout</span>
        <div class="seg-group" role="group" aria-label="Transfers display layout">
          <button
            type="button"
            class="seg-btn"
            class:active={uiPrefs.transfersLayout === 'grouped'}
            onclick={() => uiPrefs.setTransfersLayout('grouped')}
          >
            Grouped
          </button>
          <button
            type="button"
            class="seg-btn"
            class:active={uiPrefs.transfersLayout === 'flat'}
            onclick={() => uiPrefs.setTransfersLayout('flat')}
          >
            Flat
          </button>
        </div>
      </div>
    </div>
  </fieldset>
{/snippet}

<PageFrame label="Settings">
  {#snippet toolbar()}
    <strong>Settings</strong>
    <div class="spacer"></div>
    <button
      type="button"
      class="btn btn-ghost"
      onclick={() => router.navigate('shares')}
      title="Manage shared folders and ignore filters"
    >
      <HardDrive size={13} />
      Shares
    </button>
    <button
      type="button"
      class="btn btn-ghost"
      disabled={!draft}
      onclick={() => {
        if (configRes.current) hydrate(configRes.current);
      }}
    >
      <RotateCcw size={13} />
      Reset
    </button>
    <button
      type="submit"
      form="daemon-config-form"
      class="btn btn-primary"
      disabled={!draft || saving}
    >
      {#if saving}
        <span class="spin" aria-hidden="true"><LoaderCircle size={14} /></span>
        Saving...
      {:else}
        <Save size={14} />
        Save & Apply
      {/if}
    </button>
  {/snippet}

  <div class="settings-scroll">
    {#if draft}
      <form id="daemon-config-form" class="settings-grid" onsubmit={handleSave}>
        <div class="settings-col">
          {@render displayFieldset()}

          <fieldset class="panel sec">
            <legend>Default Search Ranking</legend>
            <RankingEditor value={rankDraft} onchange={(next) => (rankDraft = next)} />
          </fieldset>

          <fieldset class="panel sec">
            <legend>Downloads & Paths</legend>
            <div class="grid-3">
              <label class="fg">
                <span>Download Directory</span>
                <input class="field" type="text" bind:value={draft.download_dir} />
              </label>
              <label class="fg">
                <span>Incomplete Directory</span>
                <input class="field" type="text" bind:value={draft.incomplete_dir} />
              </label>
              <label class="fg">
                <span>Data Directory (SQLite)</span>
                <input class="field" type="text" bind:value={draft.data_dir} />
              </label>
            </div>
            <div class="fg">
              <span>Download Path Template (Go <code>text/template</code>)</span>
              <input
                class="field mono"
                type="text"
                bind:value={draft.download_path_template}
                aria-label="Download path template"
              />
              <div class="preset-row">
                {#each DOWNLOAD_PRESETS as [label, tmpl] (label)}
                  <button
                    type="button"
                    class="btn btn-sm"
                    class:btn-primary={draft.download_path_template === tmpl}
                    onclick={() => {
                      if (draft) draft.download_path_template = tmpl;
                    }}
                  >
                    {label}
                  </button>
                {/each}
              </div>
              <p class="hint">
                Variables: <code>.Folder</code>, <code>.Parent</code>, <code>.Tree</code>,
                <code>.User</code>, <code>.File</code>, <code>.Ext</code>. Halfway downloads keep
                their queued path until finished.
              </p>
            </div>
            <div class="grid-2">
              <label class="fg">
                <span>Auto-Buddy on Download</span>
                <select class="field" bind:value={draft.auto_buddy_on_download}>
                  <option value="off">Off</option>
                  <option value="enqueue">When download is queued</option>
                  <option value="complete">When download completes</option>
                </select>
              </label>
              <label class="fg">
                <span>Auto-Buddy Note (blank = Downloaded: &lt;folder&gt;)</span>
                <input
                  class="field"
                  type="text"
                  bind:value={draft.auto_buddy_note}
                  placeholder="Optional custom note..."
                />
              </label>
            </div>
          </fieldset>
        </div>

        <div class="settings-col">
          <fieldset class="panel sec">
            <legend>Soulseek Account & Network</legend>
            <div class="grid-2">
              <label class="fg">
                <span>Username</span>
                <input class="field" type="text" bind:value={draft.username} />
              </label>
              <label class="fg">
                <span>
                  Password
                  {#if draft.password_set}
                    <em class="hint">(configured)</em>
                  {/if}
                </span>
                <input
                  class="field"
                  type="password"
                  bind:value={passwordDraft}
                  disabled={clearPassword}
                  placeholder={draft.password_set
                    ? 'Leave blank to keep existing'
                    : 'Enter password'}
                />
              </label>
              <label class="fg">
                <span>Server Address</span>
                <input class="field" type="text" bind:value={draft.server_addr} />
              </label>
              <label class="fg">
                <span>Peer Listen Port</span>
                <input
                  class="field"
                  type="number"
                  min="1"
                  max="65535"
                  bind:value={draft.listen_port}
                />
              </label>
            </div>
            <label class="fg">
              <span>Auto-join Rooms (comma-separated)</span>
              <input class="field" type="text" bind:value={autoJoinText} />
            </label>
            <div class="checks">
              <label class="chk">
                <input type="checkbox" bind:checked={draft.auto_connect} />
                Auto-connect on startup
              </label>
              <label class="chk">
                <input type="checkbox" bind:checked={clearPassword} />
                Clear stored password
              </label>
            </div>
          </fieldset>

          <fieldset class="panel sec">
            <legend>Transfers, Search & Limits</legend>
            <div class="grid-3">
              <label class="fg">
                <span>Upload Slots</span>
                <input class="field" type="number" min="0" bind:value={draft.upload_slots} />
              </label>
              <label class="fg">
                <span>Max Download (KB/s, 0=unlim)</span>
                <input
                  class="field"
                  type="number"
                  min="0"
                  bind:value={draft.max_download_speed_kbps}
                />
              </label>
              <label class="fg">
                <span>Max Upload (KB/s, 0=unlim)</span>
                <input
                  class="field"
                  type="number"
                  min="0"
                  bind:value={draft.max_upload_speed_kbps}
                />
              </label>
              <label class="fg">
                <span>Max Queue Size</span>
                <input class="field" type="number" min="0" bind:value={draft.max_queue_size} />
              </label>
              <label class="fg">
                <span>Max User Queue Files</span>
                <input
                  class="field"
                  type="number"
                  min="0"
                  bind:value={draft.max_user_queue_files}
                />
              </label>
              <label class="fg">
                <span>Max Search Results</span>
                <input class="field" type="number" min="1" bind:value={draft.max_search_results} />
              </label>
              <label class="fg">
                <span>Min Search Chars</span>
                <input class="field" type="number" min="1" bind:value={draft.min_search_chars} />
              </label>
              <label class="fg">
                <span>Max Peers</span>
                <input class="field" type="number" min="1" bind:value={draft.max_peers} />
              </label>
              <label class="fg">
                <span>Transfer Idle Timeout (s)</span>
                <input
                  class="field"
                  type="number"
                  min="1"
                  bind:value={draft.transfer_idle_timeout_sec}
                />
              </label>
            </div>
            <div class="checks">
              <label class="chk">
                <input type="checkbox" bind:checked={draft.prefer_buddies} />
                Prioritize buddies in upload queue
              </label>
              <label class="chk">
                <input type="checkbox" bind:checked={draft.buddies_no_limits} />
                Bypass upload speed/queue limits for buddies
              </label>
            </div>
          </fieldset>

          <fieldset class="panel sec">
            <legend>HTTP Control Plane & Profile</legend>
            <div class="grid-2">
              <label class="fg">
                <span>HTTP Listen Address</span>
                <input class="field" type="text" bind:value={draft.http_listen_addr} />
              </label>
              <label class="fg">
                <span>HTTP Auth Token</span>
                <input class="field" type="password" bind:value={draft.http_auth_token} />
              </label>
            </div>
            <label class="fg">
              <span>Allowed Origins (comma-separated)</span>
              <input class="field" type="text" bind:value={originsText} />
            </label>
            <div class="fg">
              <span>Profile Picture</span>
              <div class="pic-row">
                {#if picUrl}
                  <img class="pic-preview" src={picUrl} alt="Your avatar" />
                {:else}
                  <span class="pic-fallback" aria-hidden="true"><User size={18} /></span>
                {/if}
                <div class="pic-actions">
                  <input
                    bind:this={picInputEl}
                    type="file"
                    accept="image/jpeg,image/png,image/gif"
                    class="sr-only"
                    onchange={handlePictureUpload}
                  />
                  <button
                    type="button"
                    class="btn btn-sm"
                    disabled={picBusy}
                    onclick={() => picInputEl?.click()}
                  >
                    {#if picBusy}
                      <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
                    {:else}
                      <Upload size={12} />
                    {/if}
                    Upload Image
                  </button>
                  {#if draft.user_info_picture}
                    <button
                      type="button"
                      class="btn btn-sm btn-danger"
                      disabled={picBusy}
                      onclick={handleRemovePicture}
                    >
                      <Trash2 size={12} />
                      Remove
                    </button>
                  {/if}
                  <span class="muted pic-hint">
                    Resized to 512px and metadata stripped on the daemon.
                  </span>
                </div>
              </div>
            </div>
            <label class="fg">
              <span>User Info Description</span>
              <textarea
                bind:this={descEl}
                class="field"
                rows={3}
                bind:value={draft.user_info_description}></textarea>
            </label>
          </fieldset>
        </div>
      </form>
    {:else if configRes.error}
      <div class="settings-grid">
        <div class="settings-col">
          {@render displayFieldset()}
        </div>
        <div class="settings-col">
          <EmptyState
            title="Failed to load daemon configuration"
            hint={configRes.error instanceof Error
              ? configRes.error.message
              : 'Unable to reach daemon'}
            alert
          >
            <button type="button" class="btn btn-primary" onclick={() => void configRes.refetch()}>
              Retry
            </button>
          </EmptyState>
        </div>
      </div>
    {:else}
      <div class="settings-grid">
        <div class="settings-col">
          {@render displayFieldset()}
        </div>
        <div class="settings-col">
          <LoadingState title="Loading daemon configuration..." />
        </div>
      </div>
    {/if}
  </div>
</PageFrame>

<style>
  .settings-scroll {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overflow-x: hidden;
  }

  .pic-row {
    display: flex;
    align-items: center;
    gap: 0.75rem;
  }

  .pic-preview,
  .pic-fallback {
    width: 3rem;
    height: 3rem;
    border-radius: var(--radius-sm);
    object-fit: cover;
    border: 1px solid var(--color-border);
    flex-shrink: 0;
  }

  .pic-fallback {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    background-color: var(--color-surface);
    color: var(--color-text-dim);
  }

  .pic-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
  }

  .pic-hint {
    width: 100%;
    font-size: 11.5px;
  }

  .settings-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.875rem;
    align-items: start;
    padding: 0.875rem;
    min-width: 0;
  }

  .settings-col {
    display: flex;
    flex-direction: column;
    gap: 0.875rem;
    min-width: 0;
  }

  .sec {
    margin: 0;
    min-width: 0;
    padding: 0.9rem;
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }

  legend {
    display: inline-flex;
    align-items: center;
    gap: 0.625rem;
    padding: 0 0.35rem;
    font-weight: 600;
    font-size: 13px;
  }

  .grid-2 {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.75rem;
    min-width: 0;
  }

  .grid-3 {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 0.75rem;
    min-width: 0;
  }

  .checks {
    display: flex;
    flex-wrap: wrap;
    gap: 1rem;
  }

  .preset-row {
    display: flex;
    flex-wrap: wrap;
    gap: 0.35rem;
    margin-top: 0.2rem;
  }

  .chk {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 12.5px;
  }

  .hint {
    color: var(--color-text-dim);
    font-size: 12px;
    margin: 0;
  }

  @media (max-width: 1080px) {
    .settings-grid {
      grid-template-columns: 1fr;
    }
  }

  @media (max-width: 760px) {
    .settings-grid {
      padding: 0.75rem;
      gap: 0.75rem;
    }

    .grid-2,
    .grid-3 {
      grid-template-columns: 1fr;
    }
  }
</style>
