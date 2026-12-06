<script lang="ts">
  import { FolderOpen, LoaderCircle, MessageSquare, RefreshCw, User, X } from '@lucide/svelte';
  import StatusBadge from '$lib/components/StatusBadge.svelte';
  import { userInfoModal } from '$lib/stores/userInfo.svelte';
  import { formatSpeed } from '$lib/utils/format';

  let dialogEl = $state<HTMLDialogElement | null>(null);
  let noteDraft = $state('');

  $effect(() => {
    const el = dialogEl;
    if (!el) return;
    if (userInfoModal.isOpen) {
      if (!el.open) {
        el.showModal();
      }
    } else if (el.open) {
      el.close();
    }
  });

  $effect(() => {
    noteDraft = userInfoModal.peer?.note ?? '';
  });

  function handleBackdropClick(event: MouseEvent): void {
    if (event.target === dialogEl) {
      userInfoModal.close();
    }
  }

  async function handleSaveNote(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    await userInfoModal.saveNote(noteDraft);
  }
</script>

<dialog
  bind:this={dialogEl}
  class="user-dialog"
  aria-labelledby="user-info-title"
  oncancel={(e) => {
    e.preventDefault();
    userInfoModal.close();
  }}
  onclick={handleBackdropClick}
>
  <div class="modal-card">
    <header class="modal-head">
      <div class="head-left">
        {#if userInfoModal.pictureUrl}
          <img class="avatar" src={userInfoModal.pictureUrl} alt={userInfoModal.username} />
        {:else}
          <span class="avatar-fallback" aria-hidden="true"><User size={18} /></span>
        {/if}
        <div class="head-meta">
          <div class="title-row">
            <h2 id="user-info-title" class="modal-title">{userInfoModal.username}</h2>
            {#if userInfoModal.peer}
              <StatusBadge
                kind="peer"
                value={userInfoModal.peer.status ||
                  (userInfoModal.peer.online ? 'online' : 'offline')}
              />
            {/if}
          </div>
          {#if userInfoModal.peer}
            <p class="stats-line tabular-nums">
              {(userInfoModal.peer.files_count ?? 0).toLocaleString()} files ·
              {(userInfoModal.peer.dirs_count ?? 0).toLocaleString()} folders ·
              {formatSpeed(userInfoModal.peer.upload_speed ?? 0)}
            </p>
          {/if}
        </div>
      </div>

      <div class="head-actions">
        <button
          type="button"
          class="btn btn-sm btn-ghost btn-icon"
          title="Refresh live user info"
          aria-label="Refresh live user info"
          disabled={userInfoModal.refreshingInfo}
          onclick={() => userInfoModal.refreshInfo()}
        >
          <span class:spin={userInfoModal.refreshingInfo}>
            <RefreshCw size={13} />
          </span>
        </button>
        <button
          type="button"
          class="btn btn-sm btn-ghost btn-icon"
          title="Close"
          aria-label="Close"
          onclick={() => userInfoModal.close()}
        >
          <X size={14} />
        </button>
      </div>
    </header>

    {#if userInfoModal.loading && !userInfoModal.peer}
      <div class="loading-box">
        <span class="spin" aria-hidden="true"><LoaderCircle size={15} /></span>
        <span>Loading peer details...</span>
      </div>
    {:else if userInfoModal.error && !userInfoModal.peer}
      <p class="error-text">{userInfoModal.error}</p>
    {:else if userInfoModal.peer}
      {@const peer = userInfoModal.peer}
      <div class="modal-body">
        {#if peer.description}
          <div class="bio-box">{peer.description}</div>
        {:else}
          <p class="muted-note">
            {userInfoModal.refreshingInfo
              ? 'Requesting peer profile...'
              : 'No profile description available.'}
          </p>
        {/if}

        <div class="flag-row">
          <button
            type="button"
            class="btn btn-sm"
            class:btn-primary={peer.is_buddy}
            disabled={userInfoModal.saving}
            onclick={() => userInfoModal.toggleFlag('is_buddy')}
          >
            {peer.is_buddy ? 'Buddy ✓' : 'Add Buddy'}
          </button>
          <button
            type="button"
            class="btn btn-sm"
            class:btn-danger={peer.is_banned}
            disabled={userInfoModal.saving}
            onclick={() => userInfoModal.toggleFlag('is_banned')}
          >
            {peer.is_banned ? 'Banned' : 'Ban'}
          </button>
          <button
            type="button"
            class="btn btn-sm"
            class:badge-warn={peer.is_ignored}
            disabled={userInfoModal.saving}
            onclick={() => userInfoModal.toggleFlag('is_ignored')}
          >
            {peer.is_ignored ? 'Ignored' : 'Ignore'}
          </button>
        </div>

        <form class="note-form" onsubmit={handleSaveNote}>
          <label class="fg">
            <span>Note</span>
            <div class="note-row">
              <input
                class="field grow"
                type="text"
                bind:value={noteDraft}
                placeholder="Reason or note about this user..."
              />
              <button type="submit" class="btn btn-sm btn-primary" disabled={userInfoModal.saving}>
                Save
              </button>
            </div>
          </label>
        </form>
      </div>
    {/if}

    <footer class="modal-actions">
      <button type="button" class="btn btn-sm" onclick={() => userInfoModal.openBrowse()}>
        <FolderOpen size={13} />
        {userInfoModal.browsePath ? 'Browse Folder' : 'Browse Shares'}
      </button>
      <button type="button" class="btn btn-sm btn-primary" onclick={() => userInfoModal.openPm()}>
        <MessageSquare size={13} />
        Send PM
      </button>
    </footer>
  </div>
</dialog>

<style>
  .user-dialog {
    margin: auto;
    padding: 0;
    border: none;
    background: transparent;
    color: var(--color-text);
    max-width: min(94vw, 31rem);
    width: 100%;
  }

  .user-dialog::backdrop {
    background-color: rgb(0 0 0 / 0.65);
    backdrop-filter: blur(2px);
  }

  .modal-card {
    padding: 1.15rem;
    border-radius: 10px;
    border: 1px solid var(--color-border-strong);
    background-color: var(--color-surface);
    box-shadow: 0 20px 50px rgb(0 0 0 / 0.55);
    display: flex;
    flex-direction: column;
    gap: 0.9rem;
  }

  .modal-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.75rem;
  }

  .head-left {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    min-width: 0;
  }

  .avatar,
  .avatar-fallback {
    width: 2.75rem;
    height: 2.75rem;
    border-radius: 8px;
    flex-shrink: 0;
  }

  .avatar {
    object-fit: cover;
    border: 1px solid var(--color-border);
  }

  .avatar-fallback {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    background-color: var(--color-surface-elevated);
    border: 1px solid var(--color-border);
    color: var(--color-text-muted);
  }

  .head-meta {
    min-width: 0;
  }

  .title-row {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    flex-wrap: wrap;
  }

  .modal-title {
    margin: 0;
    font-size: 15px;
    font-weight: 600;
    word-break: break-word;
  }

  .stats-line {
    margin: 0.2rem 0 0;
    font-size: 12px;
    color: var(--color-text-muted);
  }

  .head-actions {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    flex-shrink: 0;
  }

  .modal-body {
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }

  .bio-box {
    max-height: 11rem;
    overflow-y: auto;
    white-space: pre-wrap;
    word-break: break-word;
    padding: 0.65rem 0.75rem;
    border-radius: 7px;
    background-color: var(--color-bg);
    border: 1px solid var(--color-border);
    font-size: 12.5px;
    line-height: 1.45;
  }

  .muted-note,
  .loading-box {
    margin: 0;
    font-size: 12px;
    color: var(--color-text-muted);
    display: flex;
    align-items: center;
    gap: 0.4rem;
  }

  .error-text {
    margin: 0;
    color: var(--color-danger);
    font-size: 12.5px;
  }

  .flag-row,
  .note-row {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }

  .fg {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    font-size: 12px;
    color: var(--color-text-muted);
  }

  .grow {
    flex: 1;
    min-width: 0;
  }

  .modal-actions {
    display: flex;
    justify-content: flex-end;
    gap: 0.5rem;
    border-top: 1px solid var(--color-border);
    padding-top: 0.75rem;
  }
</style>
