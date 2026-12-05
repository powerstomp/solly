<script lang="ts">
  import { resource, watch } from 'runed';
  import { FolderOpen, Info, LoaderCircle, MessageSquare, Trash2, UserPlus } from '@lucide/svelte';
  import DataTable, { type TableColumn } from '$lib/components/DataTable.svelte';
  import { unwrap } from '$lib/api/client';
  import { deletePeer, listPeers, requestPeerInfo, updatePeer } from '$lib/api/generated/sdk.gen';
  import type { PeerDto } from '$lib/api/generated/types.gen';
  import { router } from '$lib/stores/router.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import { formatSpeed } from '$lib/utils/format';

  type PeerFilter = '' | 'buddy' | 'banned' | 'ignored';

  let filter = $state<PeerFilter>('');
  let fetchingInfoUser = $state('');
  let usernameInput = $state('');
  let editingNoteUser = $state('');
  let noteDraft = $state('');

  const peersRes = resource(
    () => filter,
    async (activeFilter, _prev, { signal }) => {
      const res = await unwrap(
        listPeers({
          ...(activeFilter ? { query: { filter: activeFilter } } : {}),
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

  $effect(() => {
    return sse.on('peer.updated', (updated) => {
      const idx = peersRes.current.findIndex((p) => p.username === updated.username);
      if (idx >= 0) {
        const next = peersRes.current.slice();
        next[idx] = updated;
        peersRes.mutate(next);
      } else {
        void peersRes.refetch();
      }
    });
  });

  async function addBuddy(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    const u = usernameInput.trim();
    if (!u) return;
    try {
      await unwrap(updatePeer({ path: { username: u }, body: { is_buddy: true } }));
      usernameInput = '';
      await peersRes.refetch();
      toasts.success(`Added ${u} as buddy`);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to add peer');
    }
  }

  async function toggleFlag(
    peer: PeerDto,
    field: 'is_buddy' | 'is_banned' | 'is_ignored',
  ): Promise<void> {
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
    }
  }

  async function saveNote(username: string): Promise<void> {
    try {
      const updated = await unwrap(updatePeer({ path: { username }, body: { note: noteDraft } }));
      peersRes.mutate(peersRes.current.map((p) => (p.username === updated.username ? updated : p)));
      editingNoteUser = '';
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to save note');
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
    try {
      await unwrap(deletePeer({ path: { username } }));
      peersRes.mutate(peersRes.current.filter((p) => p.username !== username));
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to delete peer');
    }
  }
</script>

<section class="peers-page" aria-label="Peers">
  <div class="toolbar">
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
        class="field"
        type="text"
        bind:value={usernameInput}
        placeholder="Add buddy username..."
        aria-label="Add buddy username"
      />
      <button type="submit" class="btn btn-sm btn-primary" disabled={!usernameInput.trim()}>
        <UserPlus size={13} />
        Add Buddy
      </button>
    </form>
  </div>

  {#snippet userCell(p: PeerDto)}
    <div class="user-cell">
      <strong>{p.username}</strong>
      {#if p.online}
        <span class="badge badge-ok">{p.status || 'online'}</span>
      {/if}
    </div>
  {/snippet}

  {#snippet flagsCell(p: PeerDto)}
    <div class="flag-btns">
      <button
        type="button"
        class="btn btn-sm"
        class:btn-primary={p.is_buddy}
        onclick={() => toggleFlag(p, 'is_buddy')}
      >
        Buddy
      </button>
      <button
        type="button"
        class="btn btn-sm"
        class:btn-danger={p.is_banned}
        onclick={() => toggleFlag(p, 'is_banned')}
      >
        Ban
      </button>
      <button
        type="button"
        class="btn btn-sm"
        class:badge-warn={p.is_ignored}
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
      {#if (p.upload_speed ?? 0) > 0}
        <span class="muted">{formatSpeed(p.upload_speed ?? 0)}</span>
      {/if}
      {#if !(p.files_count ?? 0) && !(p.upload_speed ?? 0)}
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
        <input class="field note-input" type="text" bind:value={noteDraft} />
        <button type="submit" class="btn btn-sm btn-primary">Save</button>
      </form>
    {:else}
      <button
        type="button"
        class="note-btn"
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
        class="btn btn-sm"
        title="Browse shares"
        onclick={() => router.navigate('browse', { user: p.username })}
      >
        <FolderOpen size={12} />
      </button>
      <button
        type="button"
        class="btn btn-sm"
        title="Private message"
        onclick={() => router.navigate('chat', { pm: p.username })}
      >
        <MessageSquare size={12} />
      </button>
      <button
        type="button"
        class="btn btn-sm"
        title="Request peer info"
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
        class="btn btn-sm btn-danger"
        title="Remove peer"
        onclick={() => removePeer(p.username)}
      >
        <Trash2 size={12} />
      </button>
    </div>
  {/snippet}

  <DataTable
    rows={peersRes.current}
    rowKey={(p) => p.username}
    loading={peersRes.loading}
    loadingText="Loading peers..."
    columns={[
      { key: 'user', label: 'Peer', width: '20%', cell: userCell },
      { key: 'flags', label: 'Relationship', width: '24%', cell: flagsCell },
      { key: 'stats', label: 'Stats', width: '16%', cell: statsCell },
      { key: 'note', label: 'Note', width: '26%', cell: noteCell },
      { key: 'actions', label: '', align: 'right', width: '140px', cell: actionsCell },
    ] satisfies Array<TableColumn<PeerDto>>}
    emptyText="No peers found"
  />
</section>

<style>
  .peers-page {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
  }

  .add-form,
  .flag-btns,
  .row-actions,
  .user-cell,
  .note-form,
  .peer-stats {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }

  .muted {
    color: var(--color-text-dim);
    font-size: 12px;
  }

  .spacer {
    flex: 1;
  }

  .note-input {
    width: 12rem;
    padding: 0.2rem 0.45rem;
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
</style>
