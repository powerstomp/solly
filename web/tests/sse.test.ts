import { describe, expect, test } from 'bun:test';
import { SSE_EVENT_TYPES, buildSseUrl, parseSsePayload } from '../src/lib/api/sse.ts';

describe('SSE helpers', () => {
  test('buildSseUrl omits token when empty and encodes token when set', () => {
    expect(buildSseUrl('')).toBe('/api/v1/events');
    expect(buildSseUrl('   ')).toBe('/api/v1/events');
    expect(buildSseUrl('tok+1/2=')).toBe('/api/v1/events?token=tok%2B1%2F2%3D');
  });

  test('parseSsePayload decodes valid JSON and rejects malformed JSON', () => {
    const parsed = parseSsePayload(
      'search.updated',
      JSON.stringify({
        id: 's1',
        token: 7,
        mode: 'global',
        query: 'aphex',
        hit_count: 12,
        peer_count: 3,
        preferred_matches: 2,
        revision: 4,
        idle: false,
      }),
    );
    expect(parsed).toEqual({
      id: 's1',
      token: 7,
      mode: 'global',
      query: 'aphex',
      hit_count: 12,
      peer_count: 3,
      preferred_matches: 2,
      revision: 4,
      idle: false,
    });

    expect(parseSsePayload('connection.status', '{bad json')).toBeNull();
  });

  test('includes pm.message, transfers.tick, and config.updated event types matching backend broker', () => {
    expect(SSE_EVENT_TYPES).toContain('pm.message');
    expect(SSE_EVENT_TYPES).toContain('transfers.tick');
    expect(SSE_EVENT_TYPES).toContain('config.updated');

    expect(
      parseSsePayload(
        'config.updated',
        JSON.stringify({ search_rank_spec: 'format:opus,slot', search_rank_cutoff: 2 }),
      ),
    ).toEqual({
      search_rank_spec: 'format:opus,slot',
      search_rank_cutoff: 2,
    });

    const msg = {
      id: 42,
      kind: 'pm' as const,
      channel: 'bob',
      sender: 'bob',
      body: 'hey',
      is_outgoing: false,
      timestamp: '2026-12-26T03:00:00Z',
    };
    expect(parseSsePayload('pm.message', JSON.stringify(msg))).toEqual(msg);
    expect(
      parseSsePayload(
        'chat.message',
        JSON.stringify({ ...msg, kind: 'room' as const, channel: 'indie' }),
      ),
    ).toEqual({ ...msg, kind: 'room' as const, channel: 'indie' });
  });
});
