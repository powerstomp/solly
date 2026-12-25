import { describe, expect, test } from 'bun:test';
import {
  applyFrozenTabOrder,
  computeSearchTabOrder,
  replaceIdInOrder,
} from '../src/lib/stores/searchTabOrder.ts';
import type { SearchSessionDto } from '../src/lib/api/generated/types.gen.ts';

function sess(overrides: Partial<SearchSessionDto> & { id: string }): SearchSessionDto {
  return {
    token: 1,
    query: overrides.id,
    mode: 'global',
    idle: true,
    revision: 1,
    hit_count: 0,
    peer_count: 0,
    preferred_matches: 0,
    created_at: '2026-12-01T00:00:00Z',
    last_hit_at: '2026-12-01T00:00:00Z',
    ...overrides,
  };
}

describe('searchTabOrder', () => {
  test('orders manual newest-first then wishlist prio -> unseen -> rest (newest-first)', () => {
    const items: SearchSessionDto[] = [
      sess({ id: 'm-old', created_at: '2026-12-01T10:00:00Z' }),
      sess({ id: 'm-new', created_at: '2026-12-01T12:00:00Z' }),
      sess({
        id: 'w-empty-new',
        mode: 'wishlist',
        wishlist_id: '1',
        created_at: '2026-12-01T13:00:00Z',
      }),
      sess({
        id: 'w-empty-old',
        mode: 'wishlist',
        wishlist_id: '2',
        created_at: '2026-12-01T09:00:00Z',
      }),
      sess({
        id: 'w-hit-old',
        mode: 'wishlist',
        wishlist_id: '3',
        created_at: '2026-12-01T08:00:00Z',
        hit_count: 5,
      }),
      sess({
        id: 'w-hit-new',
        mode: 'wishlist',
        wishlist_id: '4',
        created_at: '2026-12-01T11:00:00Z',
        hit_count: 2,
      }),
      sess({
        id: 'w-prio',
        mode: 'wishlist',
        wishlist_id: '5',
        created_at: '2026-12-01T07:00:00Z',
        hit_count: 3,
        preferred_matches: 1,
      }),
    ];

    const { order, wishlistIds } = computeSearchTabOrder(
      items,
      (s) => s.hit_count > 0,
      (s) => s.hit_count > 0 && s.preferred_matches > 0,
    );
    expect(order).toEqual([
      'm-new',
      'm-old',
      'w-prio',
      'w-hit-new',
      'w-hit-old',
      'w-empty-new',
      'w-empty-old',
    ]);
    expect(wishlistIds.has('w-prio')).toBe(true);
    expect(wishlistIds.has('m-new')).toBe(false);
  });

  test('applyFrozenTabOrder keeps existing tabs frozen and prepends new ones', () => {
    const frozen = ['a', 'b', 'c'];
    const current = [
      sess({ id: 'c', created_at: '2026-12-01T14:00:00Z' }),
      sess({ id: 'new', created_at: '2026-12-01T15:00:00Z' }),
      sess({ id: 'a', created_at: '2026-12-01T10:00:00Z' }),
    ];
    expect(applyFrozenTabOrder(frozen, current).map((s) => s.id)).toEqual(['new', 'a', 'c']);
  });

  test('replaceIdInOrder swaps edited tab in place', () => {
    expect(replaceIdInOrder(['a', 'b', 'c'], 'b', 'b2')).toEqual(['a', 'b2', 'c']);
    expect(replaceIdInOrder(['a', 'b', 'c'], 'b', 'c')).toEqual(['a', 'c']);
  });
});
