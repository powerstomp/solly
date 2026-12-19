<script lang="ts">
  import { resource, watch } from 'runed';
  import { SvelteSet } from 'svelte/reactivity';
  import FolderOpen from '@lucide/svelte/icons/folder-open';
  import Info from '@lucide/svelte/icons/info';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import MessageSquare from '@lucide/svelte/icons/message-square';
  import Trash2 from '@lucide/svelte/icons/trash-2';
  import UserPlus from '@lucide/svelte/icons/user-plus';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import PageFrame from '$lib/components/PageFrame.svelte';
  import StatusBadge from '$lib/components/StatusBadge.svelte';
  import { unwrap } from '$lib/api/client';
  import { deletePeer, listPeers, requestPeerInfo, updatePeer } from '$lib/api/generated/sdk.gen';
  import type { PeerDto } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { useSseEvent } from '$lib/stores/sseHooks';
  import { toasts } from '$lib/stores/toast.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';
  import { formatSpeed } from '$lib/utils/format';

  type PeerFilter = '' | 'buddy' | 'banned' | 'ignored';

  let filter = $state<PeerFilter>('');
  let fetchingInfoUser = $state('');
  let usernameInput = $state('');
  let addingBuddy = $state(false);
  let editingNoteUser = $state('');
  let noteDraft = $state('');
  const busyPeers = new SvelteSet<string>();

  const peersRes = resource(
    () => filter,
    async (f, _prev, { signal }) => {
      const res = await unwrap(
        listPeers({
          query: f ? { filter: f } : undefined,
          signal,
        }),
      );
      return res.items ?? [];
    },
    { initialValue: [] as PeerDto[] },
  );

  watch(
    () => peersRes.error,
    (err) => {
      if (err) {
        toasts.error(err instanceof Error ? err.message : 'Failed to load peers');
      }
    },
  );

  useSseEvent('peer.updated', (updated) => {
    const idx = peersRes.current.findIndex((p) => p.username === updated.username);
    if (idx >= 0) {
      const next = peersRes.current.slice();
      next[idx] = updated;
      peersRes.mutate(next);
    } else {
      void peersRes.refetch();
    }
  });

  async function addBuddy(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    const u = usernameInput.trim();
    if (!u || addingBuddy) return;
    addingBuddy = true;
    try {
      await unwrap(updatePeer({ path: { username: u }, body: { is_buddy: true } }));
      usernameInput = '';
      await peersRes.refetch();
      toasts.success(`Added ${u} as buddy`);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to add peer');
    } finally {
      addingBuddy = false;
    }
  }

  async function toggleFlag(
    peer: PeerDto,
    field: 'is_buddy' | 'is_banned' | 'is_ignored',
  ): Promise<void> {
    const key = `flag:${peer.username}`;
    if (busyPeers.has(key)) return;
    busyPeers.add(key);
    try {
      const body =
        field === 'is_buddy'
          ? { is_buddy: !peer.is_buddy }
          : field === 'is_banned'
            ? { is_banned: !peer.is_banned }
            : { is_ignored: !peer.is_ignored };
      const updated = await unwrap(updatePeer({ path: { username: peer.username }, body }));
      peersRes.mutate(peersRes.current.map((p) => (p.username === updated.username ? updated : p)));
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to update peer');
    } finally {
      busyPeers.delete(key);
    }
  }

  async function saveNote(username: string): Promise<void> {
    const key = `note:${username}`;
    if (busyPeers.has(key)) return;
    busyPeers.add(key);
    try {
      const updated = await unwrap(updatePeer({ path: { username }, body: { note: noteDraft } }));
      peersRes.mutate(peersRes.current.map((p) => (p.username === updated.username ? updated : p)));
      editingNoteUser = '';
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to save note');
    } finally {
      busyPeers.delete(key);
    }
  }

  async function fetchInfo(username: string): Promise<void> {
    if (fetchingInfoUser) return;
    fetchingInfoUser = username;
    try {
      const updated = await unwrap(requestPeerInfo({ path: { username } }));
      peersRes.mutate(peersRes.current.map((p) => (p.username === updated.username ? updated : p)));
      toasts.success(`Updated info for ${username}`);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to fetch peer info');
    } finally {
      fetchingInfoUser = '';
    }
  }

  async function removePeer(username: string): Promise<void> {
    const key = `del:${username}`;
    if (busyPeers.has(key)) return;
    busyPeers.add(key);
    try {
      await unwrap(deletePeer({ path: { username } }));
      peersRes.mutate(peersRes.current.filter((p) => p.username !== username));
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to delete peer');
    } finally {
      busyPeers.delete(key);
    }
  }
</script>

{#snippet userCell(p: PeerDto)}
  <div class="user-cell">
    <button type="button" class="user-link" onclick={() => void userInfoModal.open(p.username)}>
      {p.username}
    </button>
    <StatusBadge kind="peer" value={p.status} />
  </div>
{/snippet}

{#snippet flagsCell(p: PeerDto)}
  {@const flagsBusy = busyPeers.has(`flag:${p.username}`) || busyPeers.has(`del:${p.username}`)}
  <div class="flag-btns">
    <button
      type="button"
      class="btn btn-sm"
      class:btn-primary={p.is_buddy}
      disabled={flagsBusy}
      aria-pressed={p.is_buddy}
      onclick={() => toggleFlag(p, 'is_buddy')}
    >
      Buddy
    </button>
    <button
      type="button"
      class="btn btn-sm"
      class:btn-danger={p.is_banned}
      disabled={flagsBusy}
      aria-pressed={p.is_banned}
      onclick={() => toggleFlag(p, 'is_banned')}
    >
      Ban
    </button>
    <button
      type="button"
      class="btn btn-sm"
      class:badge-warn={p.is_ignored}
      disabled={flagsBusy}
      aria-pressed={p.is_ignored}
      onclick={() => toggleFlag(p, 'is_ignored')}
    >
      Ignore
    </button>
  </div>
{/snippet}

{#snippet statsCell(p: PeerDto)}
  <span class="peer-stats tabular-nums">
    {#if (p.files_count ?? 0) > 0}
      <span>{p.files_count?.toLocaleString()} files</span>
    {/if}
    {#if (p.dirs_count ?? 0) > 0}
      <span class="muted">{p.dirs_count?.toLocaleString()} dirs</span>
    {/if}
    {#if (p.upload_speed ?? 0) > 0}
      <span class="muted">{formatSpeed(p.upload_speed ?? 0)}</span>
    {/if}
    {#if !(p.files_count ?? 0) && !(p.dirs_count ?? 0) && !(p.upload_speed ?? 0)}
      <span class="muted">—</span>
    {/if}
  </span>
{/snippet}

{#snippet noteCell(p: PeerDto)}
  {#if editingNoteUser === p.username}
    <form
      class="note-form"
      onsubmit={(e) => {
        e.preventDefault();
        void saveNote(p.username);
      }}
    >
      <input
        class="field field-sm note-input"
        type="text"
        bind:value={noteDraft}
        disabled={busyPeers.has(`note:${p.username}`)}
        aria-label="Note for {p.username}"
        onkeydown={(e) => {
          if (e.key === 'Escape') {
            editingNoteUser = '';
          }
        }}
      />
      <button
        type="submit"
        class="btn btn-sm btn-primary"
        disabled={busyPeers.has(`note:${p.username}`)}
      >
        {busyPeers.has(`note:${p.username}`) ? 'Saving...' : 'Save'}
      </button>
      <button
        type="button"
        class="btn btn-sm btn-ghost"
        onclick={() => {
          editingNoteUser = '';
        }}
      >
        Cancel
      </button>
    </form>
  {:else}
    <button
      type="button"
      class="note-btn"
      aria-label="Edit note for {p.username}"
      onclick={() => {
        editingNoteUser = p.username;
        noteDraft = p.note;
      }}
    >
      {p.note || 'Add note...'}
    </button>
  {/if}
{/snippet}

{#snippet actionsCell(p: PeerDto)}
  <div class="row-actions">
    <button
      type="button"
      class="btn btn-sm btn-icon"
      title="Browse shares"
      aria-label="Browse shares for {p.username}"
      onclick={() => router.navigate('browse', { user: p.username })}
    >
      <FolderOpen size={12} />
    </button>
    <button
      type="button"
      class="btn btn-sm btn-icon"
      title="Private message"
      aria-label="Message {p.username}"
      onclick={() => router.navigate('chat', { pm: p.username })}
    >
      <MessageSquare size={12} />
    </button>
    <button
      type="button"
      class="btn btn-sm btn-icon"
      title="Request peer info"
      aria-label="Refresh info for {p.username}"
      disabled={fetchingInfoUser === p.username}
      onclick={() => fetchInfo(p.username)}
    >
      {#if fetchingInfoUser === p.username}
        <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
      {:else}
        <Info size={12} />
      {/if}
    </button>
    <button
      type="button"
      class="btn btn-sm btn-danger btn-icon"
      title="Remove peer"
      aria-label="Remove {p.username}"
      disabled={busyPeers.has(`del:${p.username}`)}
      onclick={() => removePeer(p.username)}
    >
      {#if busyPeers.has(`del:${p.username}`)}
        <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
      {:else}
        <Trash2 size={12} />
      {/if}
    </button>
  </div>
{/snippet}

{#snippet peerMobileCard(p: PeerDto)}
  <div class="mc-top">
    {@render userCell(p)}
    {@render statsCell(p)}
  </div>
  <div class="mc-note">{@render noteCell(p)}</div>
  <div class="mc-bottom">
    {@render flagsCell(p)}
    {@render actionsCell(p)}
  </div>
{/snippet}

<PageFrame label="Peers">
  {#snippet toolbar()}
    <div class="seg-group" role="group" aria-label="Filter peers">
      {#each [['', 'All'], ['buddy', 'Buddies'], ['banned', 'Banned'], ['ignored', 'Ignored']] as const as [val, label] (val)}
        <button
          type="button"
          class="seg-btn"
          class:active={filter === val}
          onclick={() => {
            filter = val;
          }}
        >
          {label}
        </button>
      {/each}
    </div>

    <div class="spacer"></div>

    <form class="add-form" onsubmit={addBuddy}>
      <input
        class="field grow"
        type="text"
        bind:value={usernameInput}
        placeholder="Add buddy username..."
        aria-label="Add buddy username"
      />
      <button type="submit" class="btn btn-primary" disabled={!usernameInput.trim() || addingBuddy}>
        {#if addingBuddy}
          <span class="spin" aria-hidden="true"><LoaderCircle size={14} /></span>
        {:else}
          <UserPlus size={14} />
        {/if}
        Add Buddy
      </button>
    </form>
  {/snippet}

  {#if peersRes.error && peersRes.current.length === 0}
    <EmptyState
      title="Failed to load peers"
      hint={peersRes.error instanceof Error ? peersRes.error.message : 'Unable to reach daemon'}
      alert
    >
      <button type="button" class="btn btn-primary" onclick={() => void peersRes.refetch()}>
        Retry
      </button>
    </EmptyState>
  {:else}
    <DataTable
      rows={peersRes.current}
      rowKey={(p) => p.username}
      loading={peersRes.loading}
      loadingText="Loading peers..."
      mobileCard={peerMobileCard}
      columns={[
        { key: 'user', label: 'Peer', width: '20%', cell: userCell },
        { key: 'flags', label: 'Relationship', width: '24%', cell: flagsCell },
        { key: 'stats', label: 'Stats', width: '16%', cell: statsCell },
        { key: 'note', label: 'Note', width: '26%', cell: noteCell },
        { key: 'actions', label: '', align: 'right', width: '140px', cell: actionsCell },
      ] satisfies Array<TableColumn<PeerDto>>}
      emptyText="No peers found"
    />
  {/if}
</PageFrame>

<style>
  .add-form,
  .flag-btns,
  .note-form,
  .peer-stats {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    flex-wrap: wrap;
  }

  .note-input {
    width: 12rem;
  }

  .note-btn {
    border: none;
    background: transparent;
    padding: 0;
    color: var(--color-text-muted);
    text-align: left;
  }

  .note-btn:hover {
    color: var(--color-text);
  }

  .mc-top,
  .mc-bottom {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.45rem;
  }

  .mc-note {
    font-size: 12.5px;
  }
</style>
