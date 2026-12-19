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

export function isWishlistSession(
  sess: Pick<SearchSessionDto, 'id' | 'mode' | 'wishlist_id'>,
): boolean {
  return Boolean(sess.wishlist_id) || sess.mode === 'wishlist' || sess.id.startsWith('wishlist-');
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
      const evWishlistId = ev.wishlist_id;
      const evMode = ev.mode;
      if (idx >= 0) {
        const next = list.slice();
        const prev = next[idx]!;
        next[idx] = {
          ...prev,
          hit_count: ev.hit_count,
          peer_count: ev.peer_count,
          preferred_matches: ev.preferred_matches ?? prev.preferred_matches,
          revision: ev.revision,
          idle: ev.idle,
          ...(evMode ? { mode: evMode } : {}),
          ...(evWishlistId !== undefined ? { wishlist_id: evWishlistId || undefined } : {}),
        };
        this.sessionsRes.mutate(next);
      } else {
        void this.sessionsRes.refetch();
      }

      const wId =
        evWishlistId ||
        (idx >= 0 ? list[idx]!.wishlist_id : undefined) ||
        (ev.search_id.startsWith('wishlist-') ? ev.search_id.slice('wishlist-'.length) : '');
      if (wId) {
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
    const idx = this.sessions.findIndex((s) => s.id === sess.id);
    if (idx >= 0) {
      const next = this.sessions.slice();
      next[idx] = sess;
      this.sessionsRes.mutate(next);
    } else {
      this.sessionsRes.mutate([sess, ...this.sessions]);
    }
    this.markSessionSeen(sess.id, sess.hit_count);
  }

  async closeSession(id: string): Promise<boolean> {
    try {
      const target = this.sessions.find((s) => s.id === id);
      await unwrap(stopSearch({ path: { id } }));
      this.sessionsRes.mutate(this.sessions.filter((s) => s.id !== id));
      if (this.seenHits.current[id] !== undefined) {
        const next = { ...this.seenHits.current };
        delete next[id];
        this.seenHits.current = next;
      }
      const wId =
        target?.wishlist_id || (id.startsWith('wishlist-') ? id.slice('wishlist-'.length) : '');
      if (wId) {
        const curBundle = this.wishlistsRes.current;
        this.wishlistsRes.mutate({
          ...curBundle,
          items: curBundle.items.map((w) =>
            w.id === wId
              ? { ...w, session_id: '', hit_count: 0, peer_count: 0, preferred_matches: 0 }
              : w,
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
      const curBundle = this.wishlistsRes.current;
      const idx = curBundle.items.findIndex((w) => w.id === dto.id);
      if (idx >= 0) {
        const nextItems = curBundle.items.slice();
        nextItems[idx] = dto;
        this.wishlistsRes.mutate({ ...curBundle, items: nextItems });
      } else {
        this.wishlistsRes.mutate({ ...curBundle, items: [...curBundle.items, dto] });
      }
      return dto;
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to save wishlist');
      return null;
    }
  }

  async removeWishlist(
    id: string,
    opts?: { demoteSession?: boolean },
  ): Promise<{ ok: boolean; demotedSession?: SearchSessionDto }> {
    try {
      const res = await unwrap(
        deleteWishlist({
          path: { id },
          query: opts?.demoteSession ? { demote_session: true } : undefined,
        }),
      );
      const curBundle = this.wishlistsRes.current;
      this.wishlistsRes.mutate({
        ...curBundle,
        items: curBundle.items.filter((w) => w.id !== id),
      });
      const demoted = res.demoted_session;
      if (demoted) {
        const nextSessions = this.sessions.some(
          (s) => s.id === demoted.id || s.wishlist_id === id || s.id === `wishlist-${id}`,
        )
          ? this.sessions.map((s) =>
              s.id === demoted.id || s.wishlist_id === id || s.id === `wishlist-${id}`
                ? demoted
                : s,
            )
          : [demoted, ...this.sessions];
        this.sessionsRes.mutate(nextSessions);
        return { ok: true, demotedSession: demoted };
      }
      this.sessionsRes.mutate(
        this.sessions.filter((s) => s.wishlist_id !== id && s.id !== `wishlist-${id}`),
      );
      return { ok: true };
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to delete wishlist');
      return { ok: false };
    }
  }

  async toggleWishlistQuery(
    query: string,
    sess?: SearchSessionDto,
  ): Promise<{ newActiveId?: string }> {
    const trimmed = query.trim();
    if (!trimmed) return {};
    const existing =
      (sess?.wishlist_id ? this.wishlists.find((w) => w.id === sess.wishlist_id) : undefined) ??
      this.wishlistForQuery(trimmed);
    if (existing) {
      const demoteSession = Boolean(
        sess && (sess.wishlist_id === existing.id || sess.id === `wishlist-${existing.id}`),
      );
      const res = await this.removeWishlist(existing.id, { demoteSession });
      if (res.ok) {
        toasts.push(`Removed "${existing.query}" from wishlists`, 'info');
        if (res.demotedSession && sess && this.activeSearchId === sess.id) {
          return { newActiveId: res.demotedSession.id };
        }
      }
      return {};
    }
    const created = await this.saveWishlist({
      query: trimmed,
      auto_search: true,
      ...(sess ? { from_search_id: sess.id } : {}),
    });
    if (created) {
      toasts.success(`Saved "${created.query}" to wishlists`);
      if (sess) {
        // Update session in place so tab stays put with zero flicker or reorder.
        const targetId = created.session_id || sess.id;
        const nextSessions = this.sessions.map((s) =>
          s.id === sess.id
            ? {
                ...s,
                id: targetId,
                mode: 'wishlist' as const,
                wishlist_id: created.id,
              }
            : s,
        );
        this.sessionsRes.mutate(nextSessions);
        if (this.activeSearchId === sess.id && targetId !== sess.id) {
          this.markSessionSeen(targetId, created.hit_count);
          return { newActiveId: targetId };
        }
      }
    }
    return {};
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
