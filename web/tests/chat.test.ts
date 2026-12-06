import { describe, expect, test } from 'bun:test';
import {
  appendLiveMessage,
  prependOlderPage,
  toChronologicalPage,
} from '../src/lib/stores/chatHelpers.ts';
import { evaluateIncomingChat, mentionsUsername } from '../src/lib/stores/chatNotifyHelpers.ts';
import type { ChatMessageDto } from '../src/lib/api/generated/types.gen.ts';

function msg(id: number, body: string): ChatMessageDto {
  return {
    id,
    kind: 'pm',
    channel: 'cz75',
    sender: 'cz75',
    body,
    is_outgoing: false,
    timestamp: new Date(id * 1000).toISOString(),
  };
}

describe('chat ordering helpers', () => {
  test('toChronologicalPage reverses newest-first backend response without mutating', () => {
    const backendDesc = [msg(3, 'latest'), msg(2, 'middle'), msg(1, 'oldest')];
    const chrono = toChronologicalPage(backendDesc);
    expect(chrono.map((m) => m.id)).toEqual([1, 2, 3]);
    expect(backendDesc.map((m) => m.id)).toEqual([3, 2, 1]);
  });

  test('prependOlderPage keeps oldest at top and deduplicates', () => {
    const current = [msg(4, 'fourth'), msg(5, 'fifth')];
    const olderDesc = [msg(4, 'dup'), msg(3, 'third'), msg(2, 'second')];
    const merged = prependOlderPage(current, olderDesc);
    expect(merged.map((m) => m.id)).toEqual([2, 3, 4, 5]);
  });

  test('appendLiveMessage places sent/received message at bottom and deduplicates', () => {
    const current = [msg(1, 'first'), msg(2, 'second')];
    const appended = appendLiveMessage(current, msg(3, 'third'));
    expect(appended.map((m) => m.id)).toEqual([1, 2, 3]);
    expect(appendLiveMessage(appended, msg(3, 'dup')).map((m) => m.id)).toEqual([1, 2, 3]);
  });
});

describe('chat notification helpers', () => {
  test('mentionsUsername detects whole-word case-insensitive mentions', () => {
    expect(mentionsUsername('hey Alice, check this', 'alice')).toBe(true);
    expect(mentionsUsername('@alice: welcome', 'alice')).toBe(true);
    expect(mentionsUsername('malice is not a mention', 'alice')).toBe(false);
    expect(mentionsUsername('nothing', '')).toBe(false);
  });

  test('evaluateIncomingChat handles unread counts and alerts', () => {
    expect(
      evaluateIncomingChat({
        isOutgoing: true,
        visibleChannelKey: '',
        msgChannelKey: 'pm:bob',
        kind: 'pm',
        body: 'hi',
        selfUsername: 'alice',
        pageVisible: true,
      }),
    ).toEqual({ unreadDelta: 0, shouldAlert: false });

    expect(
      evaluateIncomingChat({
        isOutgoing: false,
        visibleChannelKey: 'room:indie',
        msgChannelKey: 'pm:bob',
        kind: 'pm',
        body: 'hello',
        selfUsername: 'alice',
        pageVisible: true,
      }),
    ).toEqual({ unreadDelta: 1, shouldAlert: true });

    expect(
      evaluateIncomingChat({
        isOutgoing: false,
        visibleChannelKey: 'room:indie',
        msgChannelKey: 'room:indie',
        kind: 'room',
        body: 'hey alice!',
        selfUsername: 'alice',
        pageVisible: false,
      }),
    ).toEqual({ unreadDelta: 0, shouldAlert: true });

    expect(
      evaluateIncomingChat({
        isOutgoing: false,
        visibleChannelKey: 'room:indie',
        msgChannelKey: 'room:ambient',
        kind: 'room',
        body: 'general chatter',
        selfUsername: 'alice',
        pageVisible: true,
      }),
    ).toEqual({ unreadDelta: 1, shouldAlert: false });
  });
});
