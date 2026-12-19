import { unwrap } from '../api/client';
import { getPeer, requestPeerInfo, updatePeer } from '../api/generated/sdk.gen';
import type { PeerDto } from '../api/generated/types.gen';
import { auth } from './auth.svelte';
import { router } from './router.svelte';
import { toasts } from './toast.svelte';

class UserInfoModalStore {
  isOpen = $state(false);
  username = $state('');
  browsePath = $state('');
  peer = $state<PeerDto | null>(null);
  pictureUrl = $state('');
  loading = $state(false);
  refreshingInfo = $state(false);
  saving = $state(false);
  error = $state('');

  private openSeq = 0;

  private clearPicture(): void {
    if (this.pictureUrl) {
      URL.revokeObjectURL(this.pictureUrl);
      this.pictureUrl = '';
    }
  }

  private async loadPicture(targetUser: string, seq: number): Promise<void> {
    this.clearPicture();
    try {
      const headers: Record<string, string> = {};
      if (auth.token.trim()) {
        headers['Authorization'] = `Bearer ${auth.token.trim()}`;
      }
      const res = await fetch(`/api/v1/peers/${encodeURIComponent(targetUser)}/picture`, {
        headers,
      });
      if (!res.ok || seq !== this.openSeq) {
        return;
      }
      const blob = await res.blob();
      if (seq !== this.openSeq) {
        return;
      }
      this.pictureUrl = URL.createObjectURL(blob);
    } catch {
      // Non-fatal; profile avatar is optional.
    }
  }

  async open(targetUser: string, browsePath = ''): Promise<void> {
    const clean = targetUser.trim();
    if (!clean) return;
    const seq = ++this.openSeq;
    this.isOpen = true;
    this.username = clean;
    this.browsePath = browsePath;
    this.peer = null;
    this.error = '';
    this.loading = true;
    this.clearPicture();

    try {
      const initial = await unwrap(getPeer({ path: { username: clean } }));
      if (seq !== this.openSeq) return;
      this.peer = initial;
      if (initial.has_picture) {
        void this.loadPicture(clean, seq);
      }
    } catch (err) {
      if (seq !== this.openSeq) return;
      this.error = err instanceof Error ? err.message : 'Failed to load peer';
    } finally {
      if (seq === this.openSeq) {
        this.loading = false;
      }
    }

    await this.refreshLiveInfo(clean, seq, false);
  }

  private async refreshLiveInfo(
    targetUser: string,
    seq: number,
    notifyOnError: boolean,
  ): Promise<void> {
    this.refreshingInfo = true;
    try {
      const live = await unwrap(requestPeerInfo({ path: { username: targetUser } }));
      if (seq !== this.openSeq) return;
      this.peer = live;
      if (live.has_picture && !this.pictureUrl) {
        void this.loadPicture(targetUser, seq);
      }
    } catch (err) {
      if (seq === this.openSeq && notifyOnError) {
        toasts.error(err instanceof Error ? err.message : 'Failed to refresh peer info');
      }
    } finally {
      if (seq === this.openSeq) {
        this.refreshingInfo = false;
      }
    }
  }

  async refreshInfo(): Promise<void> {
    if (!this.username || this.refreshingInfo) return;
    await this.refreshLiveInfo(this.username, this.openSeq, true);
  }

  close(): void {
    this.openSeq++;
    this.isOpen = false;
    this.loading = false;
    this.refreshingInfo = false;
    this.error = '';
    this.peer = null;
    this.clearPicture();
  }

  async toggleFlag(field: 'is_buddy' | 'is_banned' | 'is_ignored'): Promise<void> {
    if (!this.peer || this.saving) return;
    this.saving = true;
    try {
      const body =
        field === 'is_buddy'
          ? { is_buddy: !this.peer.is_buddy }
          : field === 'is_banned'
            ? { is_banned: !this.peer.is_banned }
            : { is_ignored: !this.peer.is_ignored };
      this.peer = await unwrap(updatePeer({ path: { username: this.peer.username }, body }));
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to update peer');
    } finally {
      this.saving = false;
    }
  }

  async saveNote(note: string): Promise<void> {
    if (!this.username || this.saving) return;
    this.saving = true;
    try {
      this.peer = await unwrap(updatePeer({ path: { username: this.username }, body: { note } }));
      toasts.success('Saved peer note');
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to save peer note');
    } finally {
      this.saving = false;
    }
  }

  openBrowse(): void {
    if (!this.username) return;
    const u = this.username;
    const p = this.browsePath;
    this.close();
    router.navigate('browse', p ? { user: u, path: p } : { user: u });
  }

  openPm(): void {
    if (!this.username) return;
    const u = this.username;
    this.close();
    router.navigate('chat', { pm: u });
  }
}

export const userInfoModal = new UserInfoModalStore();
