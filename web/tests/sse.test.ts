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
        search_id: 's1',
        token: 7,
        query: 'aphex',
        hit_count: 12,
        peer_count: 3,
        preferred_matches: 2,
        revision: 4,
        idle: false,
      }),
    );
    expect(parsed).toEqual({
      search_id: 's1',
      token: 7,
      query: 'aphex',
      hit_count: 12,
      peer_count: 3,
      preferred_matches: 2,
      revision: 4,
      idle: false,
    });

    expect(parseSsePayload('connection.status', '{bad json')).toBeNull();
  });

  test('includes pm.message event type matching backend broker', () => {
    expect(SSE_EVENT_TYPES).toContain('pm.message');
    expect(SSE_EVENT_TYPES).toContain('transfers.tick');
  });
});
