export type ChatChannelKind = 'room' | 'pm';

export function chatChannelKey(kind: ChatChannelKind, name: string): string {
  return `${kind}:${name}`;
}

export function mentionsUsername(body: string, selfUsername: string): boolean {
  const user = selfUsername.trim();
  if (!user || !body) {
    return false;
  }
  const escaped = user.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const re = new RegExp(`(^|[^a-zA-Z0-9_])${escaped}(?=$|[^a-zA-Z0-9_])`, 'i');
  return re.test(body);
}

export interface IncomingChatDecision {
  unreadDelta: number;
  shouldAlert: boolean;
}

export function evaluateIncomingChat(opts: {
  isOutgoing: boolean;
  visibleChannelKey: string;
  msgChannelKey: string;
  kind: ChatChannelKind;
  body: string;
  selfUsername: string;
  pageVisible: boolean;
}): IncomingChatDecision {
  if (opts.isOutgoing) {
    return { unreadDelta: 0, shouldAlert: false };
  }
  const mentioned = opts.kind === 'room' && mentionsUsername(opts.body, opts.selfUsername);
  const important = opts.kind === 'pm' || mentioned;
  const viewingSame =
    opts.visibleChannelKey !== '' && opts.visibleChannelKey === opts.msgChannelKey;

  if (viewingSame && opts.pageVisible) {
    return { unreadDelta: 0, shouldAlert: false };
  }
  if (viewingSame && !opts.pageVisible) {
    return { unreadDelta: 0, shouldAlert: important };
  }
  return {
    unreadDelta: 1,
    shouldAlert: important,
  };
}
