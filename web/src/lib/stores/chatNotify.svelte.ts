import { PersistedState } from 'runed';
import { SvelteMap } from 'svelte/reactivity';
import { router } from './router.svelte';
import { sse } from './sse.svelte';
import { daemonStatus } from './status.svelte';
import { toasts } from './toast.svelte';
import { chatChannelKey, evaluateIncomingChat, type ChatChannelKind } from './chatNotifyHelpers';

class ChatNotifyStore {
  private unreadMap = new SvelteMap<string, number>();
  private activeKey = $state<string>('');
  private bound = false;

  desktopEnabled = new PersistedState<boolean>('solly.chat_desktop_notify', false);

  totalUnread = $derived.by(() => {
    let total = 0;
    for (const n of this.unreadMap.values()) {
      total += n;
    }
    return total;
  });

  bindSse(): void {
    if (this.bound) return;
    this.bound = true;

    sse.on('chat.message', (ev) => {
      this.handleIncoming('room', ev.channel, ev.sender, ev.body, ev.is_outgoing);
    });

    sse.on('pm.message', (ev) => {
      this.handleIncoming('pm', ev.channel, ev.sender, ev.body, ev.is_outgoing);
    });
  }

  setActiveChannel(kind: ChatChannelKind | null, name = ''): void {
    if (!kind || !name) {
      this.activeKey = '';
      return;
    }
    const key = chatChannelKey(kind, name);
    this.activeKey = key;
    this.unreadMap.delete(key);
  }

  unreadFor(kind: ChatChannelKind, name: string): number {
    return this.unreadMap.get(chatChannelKey(kind, name)) ?? 0;
  }

  async toggleDesktopAlerts(): Promise<void> {
    if (typeof Notification === 'undefined') {
      toasts.error('Browser notifications are not supported in this browser');
      return;
    }
    if (this.desktopEnabled.current) {
      this.desktopEnabled.current = false;
      toasts.push('Desktop chat alerts disabled', 'info');
      return;
    }
    if (Notification.permission === 'denied') {
      toasts.error('Browser notification permission is blocked for this site');
      return;
    }
    if (Notification.permission !== 'granted') {
      const perm = await Notification.requestPermission();
      if (perm !== 'granted') {
        toasts.error('Notification permission not granted');
        return;
      }
    }
    this.desktopEnabled.current = true;
    toasts.success('Desktop chat alerts enabled for PMs & mentions');
  }

  private handleIncoming(
    kind: ChatChannelKind,
    channel: string,
    sender: string,
    body: string,
    isOutgoing: boolean,
  ): void {
    const key = chatChannelKey(kind, channel);
    const onChatRoute = router.current.id === 'chat';
    const visibleChannelKey = onChatRoute ? this.activeKey : '';
    const pageVisible = typeof document === 'undefined' ? true : !document.hidden;

    const decision = evaluateIncomingChat({
      isOutgoing,
      visibleChannelKey,
      msgChannelKey: key,
      kind,
      body,
      selfUsername: daemonStatus.data.username ?? '',
      pageVisible,
    });

    if (decision.unreadDelta > 0) {
      this.unreadMap.set(key, (this.unreadMap.get(key) ?? 0) + decision.unreadDelta);
    }
    if (!decision.shouldAlert) {
      return;
    }

    const title = kind === 'pm' ? `PM from ${sender}` : `Mention in #${channel} from ${sender}`;
    const preview = body.length > 90 ? `${body.slice(0, 87)}...` : body;
    if (!onChatRoute || visibleChannelKey !== key) {
      toasts.push(`${title}: ${preview}`, 'info');
    }
    if (
      !pageVisible &&
      this.desktopEnabled.current &&
      typeof Notification !== 'undefined' &&
      Notification.permission === 'granted'
    ) {
      const note = new Notification(title, { body: preview, tag: key });
      note.onclick = () => {
        window.focus();
        router.navigate('chat', kind === 'pm' ? { pm: channel } : { room: channel });
      };
    }
  }
}

export const chatNotify = new ChatNotifyStore();
