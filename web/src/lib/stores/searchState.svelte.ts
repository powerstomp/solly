import { Context, PersistedState, resource } from 'runed';
import { unwrap } from '$lib/api/client';
import {
  deleteSearchHistory,
  deleteWishlist,
  listSearchHistory,
  listSearches,
  listWishlists,
  openWishlistSearch,
  stopSearch,
  upsertWishlist,
} from '$lib/api/generated/sdk.gen';
import type {
  CreateWishlistRequest,
  SearchHistoryDto,
  SearchSessionDto,
  WishlistDto,
} from '$lib/api/generated/types.gen';
import { useSseEvent } from '$lib/stores/sseHooks';
import { toasts } from '$lib/stores/toast.svelte';

export const RECENT_HISTORY_PILL_CAP = 15;

export interface WishlistBundle {
  items: WishlistDto[];
  intervalSec: number;
  nextRunAt: string | undefined;
}

export function isWishlistSession(sess: Pick<SearchSessionDto, 'id'>): boolean {
  return sess.id.startsWith('wishlist-');
}

export function normalizeQueryKey(query: string): string {
  return query.trim().toLowerCase();
}

export class SearchStateStore {
  private readonly seenHits = new PersistedState<Record<string, number>>(
    'solly.search_seen_hits',
    {},
  );
  activeSearchId = $state<string>('');
  onSearchRoute = $state<boolean>(false);

  readonly sessionsRes = resource(
    () => null,
    async (_v, _prev, { signal }) => {
      const res = await unwrap(listSearches({ signal }));
      return res.items ?? ([] as SearchSessionDto[]);
    },
    { initialValue: [] as SearchSessionDto[] },
  );

  readonly wishlistsRes = resource(
    () => null,
    async (_v, _prev, { signal }): Promise<WishlistBundle> => {
      const res = await unwrap(listWishlists({ signal }));
      return {
        items: res.items ?? [],
        intervalSec: res.interval_sec ?? 0,
        nextRunAt: res.next_run_at,
      };
    },
    {
      initialValue: {
        items: [],
        intervalSec: 0,
        nextRunAt: undefined,
      } satisfies WishlistBundle,
    },
  );

  readonly historyRes = resource(
    () => null,
    async (_v, _prev, { signal }) => {
      const res = await unwrap(listSearchHistory({ query: { limit: 100 }, signal }));
      return res.items ?? ([] as SearchHistoryDto[]);
    },
    { initialValue: [] as SearchHistoryDto[] },
  );

  readonly sessions = $derived(this.sessionsRes.current);
  readonly wishlists = $derived(this.wishlistsRes.current.items);
  readonly wishlistIntervalSec = $derived(this.wishlistsRes.current.intervalSec);
  readonly wishlistNextRunAt = $derived(this.wishlistsRes.current.nextRunAt);
  readonly history = $derived(this.historyRes.current);
  readonly recentHistoryPills = $derived(this.history.slice(0, RECENT_HISTORY_PILL_CAP));

  private readonly wishlistByNormQuery = $derived.by(() => {
    const map = new Map<string, WishlistDto>();
    for (const w of this.wishlists) {
      map.set(normalizeQueryKey(w.query), w);
    }
    return map;
  });

  readonly wishlistUnseenCount = $derived.by(() => {
    let total = 0;
    for (const w of this.wishlists) {
      const sid = `wishlist-${w.id}`;
      if (this.onSearchRoute && this.activeSearchId === sid) continue;
      const seen = this.seenHits.current[sid] ?? 0;
      if (w.hit_count > seen) {
        total += 1;
      }
    }
    return total;
  });

  readonly backgroundSearchAlertCount = $derived.by(() => {
    let count = 0;
    for (const s of this.sessions) {
      if (this.onSearchRoute && this.activeSearchId === s.id) continue;
      const seen = this.seenHits.current[s.id] ?? 0;
      if (s.hit_count > seen) {
        count += 1;
      }
    }
    return count;
  });

  constructor() {
    useSseEvent('search.updated', (ev) => {
      const list = this.sessionsRes.current;
      const idx = list.findIndex((s) => s.id === ev.search_id);
      if (idx >= 0) {
        const next = list.slice();
        next[idx] = {
          ...next[idx]!,
          hit_count: ev.hit_count,
          peer_count: ev.peer_count,
          preferred_matches: ev.preferred_matches ?? next[idx]!.preferred_matches,
          revision: ev.revision,
          idle: ev.idle,
        };
        this.sessionsRes.mutate(next);
      } else {
        void this.sessionsRes.refetch();
      }

      if (ev.search_id.startsWith('wishlist-')) {
        const wId = ev.search_id.slice('wishlist-'.length);
        const curBundle = this.wishlistsRes.current;
        const wIdx = curBundle.items.findIndex((w) => w.id === wId);
        if (wIdx >= 0) {
          const nextItems = curBundle.items.slice();
          nextItems[wIdx] = {
            ...nextItems[wIdx]!,
            session_id: ev.search_id,
            hit_count: ev.hit_count,
            peer_count: ev.peer_count,
            preferred_matches: ev.preferred_matches ?? nextItems[wIdx]!.preferred_matches,
            revision: ev.revision,
          };
          this.wishlistsRes.mutate({ ...curBundle, items: nextItems });
        }
      }

      if (this.onSearchRoute && this.activeSearchId === ev.search_id) {
        this.markSessionSeen(ev.search_id, ev.hit_count);
      }
    });

    useSseEvent('wishlist.updated', (ev) => {
      const curBundle = this.wishlistsRes.current;
      if (ev.deleted) {
        this.wishlistsRes.mutate({
          ...curBundle,
          items: curBundle.items.filter((w) => w.id !== ev.id),
        });
        return;
      }
      const idx = curBundle.items.findIndex((w) => w.id === ev.id);
      if (idx >= 0) {
        const nextItems = curBundle.items.slice();
        nextItems[idx] = ev;
        this.wishlistsRes.mutate({ ...curBundle, items: nextItems });
      } else {
        this.wishlistsRes.mutate({ ...curBundle, items: [...curBundle.items, ev] });
      }
    });
  }

  refreshAll(): void {
    void this.sessionsRes.refetch();
    void this.wishlistsRes.refetch();
    void this.historyRes.refetch();
  }

  wishlistForQuery(query: string): WishlistDto | undefined {
    return this.wishlistByNormQuery.get(normalizeQueryKey(query));
  }

  isWishlistedQuery(query: string): boolean {
    return this.wishlistByNormQuery.has(normalizeQueryKey(query));
  }

  unseenHitsFor(sess: Pick<SearchSessionDto, 'id' | 'hit_count'>): number {
    const seen = this.seenHits.current[sess.id] ?? 0;
    return Math.max(0, sess.hit_count - seen);
  }

  hasUnseenPreferred(
    sess: Pick<SearchSessionDto, 'id' | 'hit_count' | 'preferred_matches'>,
  ): boolean {
    return this.unseenHitsFor(sess) > 0 && (sess.preferred_matches ?? 0) > 0;
  }

  markSessionSeen(id: string, hitCount: number): void {
    if (!id) return;
    const prev = this.seenHits.current[id];
    if (prev === hitCount) return;
    this.seenHits.current = { ...this.seenHits.current, [id]: hitCount };
  }

  upsertSession(sess: SearchSessionDto): void {
    this.sessionsRes.mutate([sess, ...this.sessions.filter((s) => s.id !== sess.id)]);
    this.markSessionSeen(sess.id, sess.hit_count);
  }

  async closeSession(id: string): Promise<boolean> {
    try {
      await unwrap(stopSearch({ path: { id } }));
      this.sessionsRes.mutate(this.sessions.filter((s) => s.id !== id));
      if (this.seenHits.current[id] !== undefined) {
        const next = { ...this.seenHits.current };
        delete next[id];
        this.seenHits.current = next;
      }
      if (id.startsWith('wishlist-')) {
        const wId = id.slice('wishlist-'.length);
        const curBundle = this.wishlistsRes.current;
        this.wishlistsRes.mutate({
          ...curBundle,
          items: curBundle.items.map((w) =>
            w.id === wId ? { ...w, hit_count: 0, peer_count: 0, preferred_matches: 0 } : w,
          ),
        });
      }
      return true;
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to stop search');
      return false;
    }
  }

  async saveWishlist(body: CreateWishlistRequest): Promise<WishlistDto | null> {
    try {
      const dto = await unwrap(upsertWishlist({ body }));
      await this.wishlistsRes.refetch();
      return dto;
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to save wishlist');
      return null;
    }
  }

  async removeWishlist(id: string): Promise<boolean> {
    try {
      await unwrap(deleteWishlist({ path: { id } }));
      const curBundle = this.wishlistsRes.current;
      this.wishlistsRes.mutate({
        ...curBundle,
        items: curBundle.items.filter((w) => w.id !== id),
      });
      const sid = `wishlist-${id}`;
      if (this.sessions.some((s) => s.id === sid)) {
        this.sessionsRes.mutate(this.sessions.filter((s) => s.id !== sid));
      }
      return true;
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to delete wishlist');
      return false;
    }
  }

  async toggleWishlistQuery(query: string): Promise<void> {
    const trimmed = query.trim();
    if (!trimmed) return;
    const existing = this.wishlistForQuery(trimmed);
    if (existing) {
      const ok = await this.removeWishlist(existing.id);
      if (ok) {
        toasts.push(`Removed "${existing.query}" from wishlists`, 'info');
      }
      return;
    }
    const created = await this.saveWishlist({ query: trimmed, auto_search: true });
    if (created) {
      toasts.success(`Saved "${created.query}" to wishlists`);
    }
  }

  async openWishlistTab(id: string): Promise<SearchSessionDto | null> {
    try {
      const sess = await unwrap(openWishlistSearch({ path: { id } }));
      this.upsertSession(sess);
      return sess;
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to open wishlist search');
      return null;
    }
  }

  async removeHistory(query?: string): Promise<void> {
    try {
      await unwrap(deleteSearchHistory(query ? { query: { query } } : undefined));
      await this.historyRes.refetch();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to delete history');
    }
  }
}

export const searchStateContext = new Context<SearchStateStore>('solly.searchState');
