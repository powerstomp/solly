import { describe, expect, test } from 'bun:test';
import { buildHref, parseLocation } from '../src/lib/stores/routerHelpers.ts';

describe('SPA router helpers', () => {
  test('parseLocation defaults unknown/root paths to search', () => {
    expect(parseLocation('/', '')).toEqual({ id: 'search', params: {} });
    expect(parseLocation('/unknown', '')).toEqual({ id: 'search', params: {} });
  });

  test('parseLocation extracts valid route and query params', () => {
    expect(parseLocation('/browse', '?user=alice&path=music')).toEqual({
      id: 'browse',
      params: { user: 'alice', path: 'music' },
    });
  });

  test('buildHref formats route with non-empty query params', () => {
    expect(buildHref('transfers')).toBe('/transfers');
    expect(buildHref('chat', { room: 'indie', empty: '' })).toBe('/chat?room=indie');
  });
});
