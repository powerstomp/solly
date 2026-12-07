<script lang="ts">
  import { resource, watch } from 'runed';
  import { tick } from 'svelte';
  import {
    Bell,
    BellOff,
    FolderOpen,
    LoaderCircle,
    LogOut,
    MessageSquare,
    Plus,
    Search,
    Send,
  } from '@lucide/svelte';
  import EmptyState from '$lib/components/EmptyState.svelte';
  import LoadingState from '$lib/components/LoadingState.svelte';
  import { unwrap } from '$lib/api/client';
  import {
    joinRoom,
    leaveRoom,
    listPms,
    listRoomMessages,
    listRooms,
    sayRoom,
    searchChat,
    sendPm,
  } from '$lib/api/generated/sdk.gen';
  import type { ChatMessageDto, RoomInfo } from '$lib/api/generated/types.gen';
  import {
    appendLiveMessage,
    prependOlderPage,
    toChronologicalPage,
  } from '$lib/stores/chatHelpers';
  import { chatNotify } from '$lib/stores/chatNotify.svelte';
  import { router } from '$lib/stores/router.svelte';
  import { sse } from '$lib/stores/sse.svelte';
  import { toasts } from '$lib/stores/toast.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';
  import { formatTimestamp } from '$lib/utils/format';

  type ChannelRef = { kind: 'room' | 'pm'; name: string };

  let pmPeers = $state<string[]>([]);
  let active = $state<ChannelRef | null>(null);
  let loadingOlder = $state(false);
  let msgLogEl = $state<HTMLDivElement | null>(null);
  let scrollOnNextMessages = false;

  let joinInput = $state('');
  let pmInput = $state('');
  let composer = $state('');
  let sending = $state(false);

  let searchOpen = $state(false);
  let searchQuery = $state('');
  let searchResults = $state<ChatMessageDto[]>([]);

  const roomsRes = resource(
    () => null,
    async (_v, _prev, { signal }) => {
      const res = await unwrap(listRooms({ signal }));
      const joined = res.joined ?? [];
      const savedPms = res.pm_peers ?? [];
      for (const peer of savedPms) {
        if (peer && !pmPeers.includes(peer)) {
          pmPeers = [...pmPeers, peer];
        }
      }
      if (!active) {
        const paramRoom = router.current.params['room'];
        const paramPm = router.current.params['pm'];
        if (paramPm) {
          if (!pmPeers.includes(paramPm)) pmPeers = [paramPm, ...pmPeers];
          openChannel({ kind: 'pm', name: paramPm });
        } else if (paramRoom) {
          openChannel({ kind: 'room', name: paramRoom });
        } else if (joined[0]) {
          openChannel({ kind: 'room', name: joined[0] });
        } else if (pmPeers[0]) {
          openChannel({ kind: 'pm', name: pmPeers[0] });
        }
      }
      return {
        joined,
        available: res.available ?? ([] as RoomInfo[]),
      };
    },
    { once: true, initialValue: { joined: [] as string[], available: [] as RoomInfo[] } },
  );

  let joinedRooms = $derived(roomsRes.current.joined);
  let availableRooms = $derived(roomsRes.current.available);
  let loadingRooms = $derived(roomsRes.loading && joinedRooms.length === 0);

  const messagesRes = resource(
    () => active,
    async (ch, _prev, { signal }) => {
      if (!ch) {
        return { items: [] as ChatMessageDto[], hasMore: false };
      }
      const res =
        ch.kind === 'room'
          ? await unwrap(
              listRoomMessages({ path: { room: ch.name }, query: { limit: 50 }, signal }),
            )
          : await unwrap(listPms({ path: { username: ch.name }, query: { limit: 50 }, signal }));
      const raw = res.items ?? [];
      if (scrollOnNextMessages) {
        scrollOnNextMessages = false;
        void scrollToBottom();
      }
      return {
        items: toChronologicalPage(raw),
        hasMore: raw.length >= 50,
      };
    },
    { initialValue: { items: [] as ChatMessageDto[], hasMore: false } },
  );

  let messages = $derived(messagesRes.current.items);
  let hasMore = $derived(messagesRes.current.hasMore);
  let loadingMsgs = $derived(messagesRes.loading);

  watch(
    () => messagesRes.error,
    (err) => {
      if (err) {
        toasts.error(err instanceof Error ? err.message : 'Failed to load messages');
      }
    },
  );

  function isNearBottom(): boolean {
    if (!msgLogEl) return true;
    return msgLogEl.scrollHeight - msgLogEl.scrollTop - msgLogEl.clientHeight < 80;
  }

  async function scrollToBottom(): Promise<void> {
    await tick();
    if (msgLogEl) {
      msgLogEl.scrollTop = msgLogEl.scrollHeight;
    }
  }

  function openChannel(ch: ChannelRef): void {
    scrollOnNextMessages = true;
    active = ch;
    messagesRes.mutate({ items: [], hasMore: false });
    router.navigate('chat', ch.kind === 'room' ? { room: ch.name } : { pm: ch.name }, true);
  }

  async function loadOlder(): Promise<void> {
    const target = active;
    if (!target || messages.length === 0 || loadingOlder) return;
    const oldestId = messages[0]?.id ?? 0;
    if (!oldestId) return;
    loadingOlder = true;
    const prevHeight = msgLogEl?.scrollHeight ?? 0;
    const prevTop = msgLogEl?.scrollTop ?? 0;
    try {
      const res =
        target.kind === 'room'
          ? await unwrap(
              listRoomMessages({
                path: { room: target.name },
                query: { before_id: oldestId, limit: 50 },
              }),
            )
          : await unwrap(
              listPms({
                path: { username: target.name },
                query: { before_id: oldestId, limit: 50 },
              }),
            );
      if (active?.kind !== target.kind || active?.name !== target.name) return;
      const older = res.items ?? [];
      messagesRes.mutate({
        items: prependOlderPage(messages, older),
        hasMore: older.length >= 50,
      });
      await tick();
      if (msgLogEl) {
        msgLogEl.scrollTop = prevTop + (msgLogEl.scrollHeight - prevHeight);
      }
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to load older messages');
    } finally {
      loadingOlder = false;
    }
  }

  $effect(() => {
    if (active) {
      chatNotify.setActiveChannel(active.kind, active.name);
    } else {
      chatNotify.setActiveChannel(null);
    }
    return () => {
      chatNotify.setActiveChannel(null);
    };
  });

  $effect(() => {
    const offRoom = sse.on('chat.message', (ev) => {
      if (active?.kind === 'room' && active.name === ev.room) {
        const stick = isNearBottom();
        messagesRes.mutate({
          items: appendLiveMessage(messages, {
            id: ev.id,
            kind: 'room',
            channel: ev.room,
            sender: ev.sender,
            body: ev.body,
            is_outgoing: ev.is_outgoing,
            timestamp: new Date(ev.timestamp * 1000).toISOString(),
          }),
          hasMore,
        });
        if (stick) void scrollToBottom();
      }
    });

    const offPm = sse.on('pm.message', (ev) => {
      if (!pmPeers.includes(ev.peer)) {
        pmPeers = [ev.peer, ...pmPeers];
      }
      if (active?.kind === 'pm' && active.name === ev.peer) {
        const stick = isNearBottom();
        messagesRes.mutate({
          items: appendLiveMessage(messages, {
            id: ev.id,
            kind: 'pm',
            channel: ev.peer,
            sender: ev.sender,
            body: ev.body,
            is_outgoing: ev.is_outgoing,
            timestamp: new Date(ev.timestamp * 1000).toISOString(),
          }),
          hasMore,
        });
        if (stick) void scrollToBottom();
      }
    });

    return () => {
      offRoom();
      offPm();
    };
  });

  async function handleJoinRoom(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    const room = joinInput.trim();
    if (!room) return;
    try {
      await unwrap(joinRoom({ path: { room } }));
      joinInput = '';
      await roomsRes.refetch();
      openChannel({ kind: 'room', name: room });
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to join room');
    }
  }

  async function handleLeaveRoom(room: string): Promise<void> {
    try {
      await unwrap(leaveRoom({ path: { room } }));
      roomsRes.mutate({
        joined: joinedRooms.filter((r) => r !== room),
        available: availableRooms,
      });
      if (active?.kind === 'room' && active.name === room) {
        active = null;
        messagesRes.mutate({ items: [], hasMore: false });
      }
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to leave room');
    }
  }

  function handleOpenPm(event: SubmitEvent): void {
    event.preventDefault();
    const user = pmInput.trim();
    if (!user) return;
    if (!pmPeers.includes(user)) {
      pmPeers = [user, ...pmPeers];
    }
    pmInput = '';
    openChannel({ kind: 'pm', name: user });
  }

  async function handleSend(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    const body = composer.trim();
    if (!active || !body) return;
    sending = true;
    try {
      const msg =
        active.kind === 'room'
          ? await unwrap(sayRoom({ path: { room: active.name }, body: { body } }))
          : await unwrap(sendPm({ path: { username: active.name }, body: { body } }));
      composer = '';
      messagesRes.mutate({
        items: appendLiveMessage(messages, msg),
        hasMore,
      });
      void scrollToBottom();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to send message');
    } finally {
      sending = false;
    }
  }

  async function handleChatSearch(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    const q = searchQuery.trim();
    if (!q) return;
    try {
      const res = await unwrap(searchChat({ query: { q, limit: 50 } }));
      searchResults = res.items ?? [];
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Chat search failed');
    }
  }
</script>

<section class="chat-page" aria-label="Chat">
  <aside class="channels-pane">
    <div class="pane-top">
      <form class="pane-form" onsubmit={handleJoinRoom}>
        <input
          class="field grow"
          type="text"
          bind:value={joinInput}
          placeholder="Join room..."
          aria-label="Room name"
        />
        <button
          type="submit"
          class="btn btn-icon btn-primary"
          disabled={!joinInput.trim()}
          aria-label="Join room"
        >
          <Plus size={14} />
        </button>
      </form>
    </div>

    <div class="pane-scroll">
      <div class="group-title">Joined Rooms</div>
      <ul class="ch-list">
        {#each joinedRooms as room (room)}
          {@const unread = chatNotify.unreadFor('room', room)}
          <li class="ch-item">
            <button
              type="button"
              class="ch-btn"
              class:active={active?.kind === 'room' && active.name === room}
              onclick={() => openChannel({ kind: 'room', name: room })}
            >
              <span>#{room}</span>
              {#if unread > 0}
                <span class="badge badge-accent tabular-nums">{unread}</span>
              {/if}
            </button>
            <button
              type="button"
              class="icon-btn"
              title="Leave room"
              onclick={() => handleLeaveRoom(room)}
            >
              <LogOut size={13} />
            </button>
          </li>
        {/each}
      </ul>

      <form class="pane-form" onsubmit={handleOpenPm}>
        <input
          class="field grow"
          type="text"
          bind:value={pmInput}
          placeholder="DM username..."
          aria-label="Direct message username"
        />
        <button
          type="submit"
          class="btn btn-icon"
          disabled={!pmInput.trim()}
          aria-label="Start direct message"
        >
          <MessageSquare size={14} />
        </button>
      </form>

      <div class="group-title">Private Messages</div>
      <ul class="ch-list">
        {#each pmPeers as peer (peer)}
          {@const unread = chatNotify.unreadFor('pm', peer)}
          <li class="ch-item">
            <button
              type="button"
              class="ch-btn"
              class:active={active?.kind === 'pm' && active.name === peer}
              onclick={() => openChannel({ kind: 'pm', name: peer })}
            >
              <span>@{peer}</span>
              {#if unread > 0}
                <span class="badge badge-accent tabular-nums">{unread}</span>
              {/if}
            </button>
          </li>
        {/each}
      </ul>

      {#if availableRooms.length > 0}
        <div class="group-title">Popular Rooms</div>
        <ul class="ch-list">
          {#each availableRooms.slice(0, 15) as r (r.name)}
            <li class="ch-item">
              <button
                type="button"
                class="ch-btn muted"
                onclick={async () => {
                  await unwrap(joinRoom({ path: { room: r.name } }));
                  await roomsRes.refetch();
                  openChannel({ kind: 'room', name: r.name });
                }}
              >
                <span>#{r.name}</span>
                <span class="badge tabular-nums">{r.users}</span>
              </button>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  </aside>

  <div class="thread-pane">
    <div class="toolbar">
      <strong>
        {#if active}
          {active.kind === 'room' ? `#${active.name}` : `@${active.name}`}
        {:else}
          Select a room or PM
        {/if}
      </strong>
      <div class="spacer"></div>
      {#if active?.kind === 'pm'}
        <button
          type="button"
          class="btn"
          title="Browse user shares"
          onclick={() => router.navigate('browse', { user: active!.name })}
        >
          <FolderOpen size={14} />
          Browse Shares
        </button>
      {/if}
      <button
        type="button"
        class="btn"
        class:btn-primary={chatNotify.desktopEnabled.current}
        title="Toggle desktop notifications for PMs & mentions"
        onclick={() => void chatNotify.toggleDesktopAlerts()}
      >
        {#if chatNotify.desktopEnabled.current}
          <Bell size={14} />
        {:else}
          <BellOff size={14} />
        {/if}
        Alerts
      </button>
      <button type="button" class="btn" onclick={() => (searchOpen = !searchOpen)}>
        <Search size={14} />
        Search History
      </button>
    </div>

    {#if searchOpen}
      <div class="search-drawer">
        <form class="search-form" onsubmit={handleChatSearch}>
          <input
            class="field grow"
            type="search"
            bind:value={searchQuery}
            placeholder="Full-text search across chat logs..."
            aria-label="Search chat messages"
          />
          <button type="submit" class="btn btn-primary">Search</button>
        </form>
        {#if searchResults.length > 0}
          <ul class="search-results">
            {#each searchResults as hit (hit.id)}
              <li>
                <span class="muted">[{hit.channel}]</span>
                <strong>{hit.sender}:</strong>
                <span>{hit.body}</span>
              </li>
            {/each}
          </ul>
        {/if}
      </div>
    {/if}

    <div class="msg-log" bind:this={msgLogEl}>
      {#if hasMore}
        <button
          type="button"
          class="btn btn-sm load-older"
          disabled={loadingOlder}
          onclick={loadOlder}
        >
          {#if loadingOlder}
            <span class="spin" aria-hidden="true"><LoaderCircle size={12} /></span>
            Loading older...
          {:else}
            Load older messages
          {/if}
        </button>
      {/if}

      {#if !active && loadingRooms}
        <LoadingState title="Loading chat rooms..." />
      {:else if !active}
        <EmptyState
          title="Rooms & Private Messages"
          hint="Join a room or start a direct message on the left."
        >
          {#snippet icon()}<MessageSquare size={28} />{/snippet}
        </EmptyState>
      {:else if loadingMsgs}
        <LoadingState title="Loading messages..." compact />
      {:else if messages.length === 0}
        <p class="muted pad">No messages yet.</p>
      {:else}
        {#each messages as msg (msg.id)}
          <article class="msg-row" class:outgoing={msg.is_outgoing}>
            <span class="msg-ts tabular-nums">{formatTimestamp(msg.timestamp)}</span>
            <button
              type="button"
              class="user-link msg-sender"
              onclick={() => void userInfoModal.open(msg.sender)}
            >
              {msg.sender}
            </button>
            <span class="msg-body">{msg.body}</span>
          </article>
        {/each}
      {/if}
    </div>

    {#if active}
      <form class="composer" onsubmit={handleSend}>
        <input
          class="field grow"
          type="text"
          bind:value={composer}
          placeholder="Message {active.kind === 'room' ? `#${active.name}` : `@${active.name}`}..."
          aria-label="Message body"
        />
        <button type="submit" class="btn btn-primary" disabled={sending || !composer.trim()}>
          <Send size={14} />
          Send
        </button>
      </form>
    {/if}
  </div>
</section>

<style>
  .chat-page {
    display: grid;
    grid-template-columns: 18rem 1fr;
    height: 100%;
    min-height: 0;
  }

  .channels-pane {
    border-right: 1px solid var(--color-border);
    background-color: var(--color-surface);
    display: flex;
    flex-direction: column;
    min-height: 0;
  }

  .pane-top {
    min-height: 3.7rem;
    padding: 0.45rem 0.65rem;
    border-bottom: 1px solid var(--color-border);
    display: flex;
    align-items: center;
    flex-shrink: 0;
  }

  .pane-scroll {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    padding: 0.65rem;
  }

  .pane-form {
    width: 100%;
    display: flex;
    gap: 0.35rem;
  }

  .grow {
    flex: 1;
    min-width: 0;
  }

  .group-title {
    margin-top: 0.4rem;
    padding: 0.15rem 0.35rem;
    font-size: 11px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--color-text-dim);
  }

  .ch-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
  }

  .ch-item {
    display: flex;
    align-items: center;
    gap: 0.2rem;
  }

  .ch-btn {
    flex: 1;
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.42rem 0.55rem;
    border: none;
    border-radius: 5px;
    background: transparent;
    text-align: left;
    font-size: 13px;
  }

  .ch-btn:hover {
    background-color: var(--color-surface-hover);
  }

  .ch-btn.active {
    background-color: var(--color-accent-soft);
    font-weight: 600;
  }

  .icon-btn {
    border: none;
    background: transparent;
    color: var(--color-text-dim);
    padding: 0.25rem;
  }

  .icon-btn:hover {
    color: var(--color-danger);
  }

  .thread-pane {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
  }

  .search-drawer {
    padding: 0.625rem 0.875rem;
    background-color: var(--color-surface-elevated);
    border-bottom: 1px solid var(--color-border);
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    max-height: 14rem;
    overflow-y: auto;
  }

  .search-form {
    display: flex;
    gap: 0.4rem;
  }

  .search-results {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    font-size: 12px;
  }

  .msg-log {
    flex: 1;
    overflow-y: auto;
    padding: 0.75rem 1rem;
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }

  .load-older {
    align-self: center;
    margin-bottom: 0.5rem;
  }

  .msg-row {
    display: flex;
    align-items: baseline;
    gap: 0.5rem;
    line-height: 1.45;
    word-break: break-word;
  }

  .msg-ts {
    color: var(--color-text-dim);
    font-family: var(--font-mono);
    font-size: 11px;
    flex-shrink: 0;
  }

  .msg-sender {
    color: var(--color-accent);
    flex-shrink: 0;
  }

  .msg-row.outgoing .msg-sender {
    color: var(--color-ok);
  }

  .composer {
    display: flex;
    gap: 0.5rem;
    padding: 0.625rem 0.875rem;
    border-top: 1px solid var(--color-border);
    background-color: var(--color-surface);
  }

  .muted {
    color: var(--color-text-dim);
    font-size: 12px;
  }

  .pad {
    padding: 0.5rem 0;
  }

  @media (max-width: 760px) {
    .chat-page {
      grid-template-columns: 1fr;
      grid-template-rows: 13rem 1fr;
    }

    .channels-pane {
      border-right: none;
      border-bottom: 1px solid var(--color-border);
    }
  }
</style>
