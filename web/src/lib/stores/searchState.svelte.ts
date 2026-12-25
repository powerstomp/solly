import { Context, PersistedState, resource } from 'runed';
import { unwrap } from '$lib/api/client';
import {
  deleteSearchHistory,
  deleteWishlist,
  listSearchHistory,
  listSearches,
  listWishlists,
  openWishlistSearch,
  startSearch,
  stopSearch,
  upsertWishlist,
} from '$lib/api/generated/sdk.gen';
import type {
  CreateWishlistRequest,
  SearchHistoryDto,
  SearchSessionDto,
  StartSearchRequest,
  WishlistDto,
} from '$lib/api/generated/types.gen';
import {
  applyFrozenTabOrder,
  computeSearchTabOrder,
  isWishlistSessionDto,
  replaceIdInOrder,
} from '$lib/stores/searchTabOrder';
import { useSseEvent } from '$lib/stores/sseHooks';
import { toasts } from '$lib/stores/toast.svelte';

export const RECENT_HISTORY_PILL_CAP = 15;
export const isWishlistSession = isWishlistSessionDto;

export interface WishlistBundle {
  items: WishlistDto[];
  intervalSec: number;
  nextRunAt: string | undefined;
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

  private frozenOrder = $state<string[]>([]);
  private frozenWishlistIds = $state<ReadonlySet<string>>(new Set());
  private hasSnapshotted = $state<boolean>(false);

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

  readonly sessions = $derived.by(() => {
    const raw = this.sessionsRes.current;
    if (!this.onSearchRoute || !this.hasSnapshotted) {
      return computeSearchTabOrder(
        raw,
        (s) => this.unseenHitsFor(s) > 0,
        (s) => this.hasUnseenPreferred(s),
      )
        .order.map((id) => raw.find((s) => s.id === id))
        .filter((s): s is SearchSessionDto => s !== undefined);
    }
    return applyFrozenTabOrder(this.frozenOrder, raw);
  });

  readonly snapshotWishlistIds = $derived(this.frozenWishlistIds);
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
    for (const s of this.sessionsRes.current) {
      if (this.onSearchRoute && this.activeSearchId === s.id) continue;
      if (s.hit_count > (this.seenHits.current[s.id] ?? 0)) {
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
        const prev = next[idx]!;
        next[idx] = {
          ...prev,
          hit_count: ev.hit_count,
          peer_count: ev.peer_count,
          preferred_matches: ev.preferred_matches ?? prev.preferred_matches,
          revision: ev.revision,
          idle: ev.idle,
          ...(ev.mode ? { mode: ev.mode } : {}),
          ...(ev.wishlist_id !== undefined ? { wishlist_id: ev.wishlist_id || undefined } : {}),
        };
        this.sessionsRes.mutate(next);
      } else {
        void this.sessionsRes.refetch();
      }

      if (this.onSearchRoute && this.activeSearchId === ev.search_id) {
        this.markSessionSeen(ev.search_id, ev.hit_count);
      }
    });

    useSseEvent('wishlist.updated', () => {
      void this.wishlistsRes.refetch();
    });
  }

  enterSearchRoute(): void {
    this.onSearchRoute = true;
    this.snapshotTabOrder();
    void this.sessionsRes.refetch();
  }

  leaveSearchRoute(): void {
    this.onSearchRoute = false;
    this.hasSnapshotted = false;
  }

  snapshotTabOrder(): void {
    const raw = this.sessionsRes.current;
    if (raw.length === 0) {
      this.frozenOrder = [];
      this.frozenWishlistIds = new Set();
      this.hasSnapshotted = false;
      return;
    }
    const { order, wishlistIds } = computeSearchTabOrder(
      raw,
      (s) => this.unseenHitsFor(s) > 0,
      (s) => this.hasUnseenPreferred(s),
    );
    this.frozenOrder = order;
    this.frozenWishlistIds = wishlistIds;
    this.hasSnapshotted = true;
  }

  ensureTabOrderSnapshotted(): void {
    if (this.onSearchRoute && !this.hasSnapshotted && this.sessionsRes.current.length > 0) {
      this.snapshotTabOrder();
    }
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
    return Math.max(0, sess.hit_count - (this.seenHits.current[sess.id] ?? 0));
  }

  hasUnseenPreferred(
    sess: Pick<SearchSessionDto, 'id' | 'hit_count' | 'preferred_matches'>,
  ): boolean {
    return this.unseenHitsFor(sess) > 0 && (sess.preferred_matches ?? 0) > 0;
  }

  markSessionSeen(id: string, hitCount: number): void {
    if (!id || this.seenHits.current[id] === hitCount) return;
    this.seenHits.current = { ...this.seenHits.current, [id]: hitCount };
  }

  private clearSeen(id: string): void {
    if (!id || this.seenHits.current[id] === undefined) return;
    const next = { ...this.seenHits.current };
    delete next[id];
    this.seenHits.current = next;
  }

  async startNewSearch(body: StartSearchRequest): Promise<SearchSessionDto | null> {
    const sess = await unwrap(startSearch({ body }));
    this.frozenOrder = [sess.id, ...this.frozenOrder.filter((id) => id !== sess.id)];
    this.hasSnapshotted = true;
    this.markSessionSeen(sess.id, sess.hit_count);
    await Promise.all([this.sessionsRes.refetch(), this.historyRes.refetch()]);
    return sess;
  }

  async editSessionQuery(
    sess: SearchSessionDto,
    nextQuery: string,
  ): Promise<SearchSessionDto | null> {
    const trimmed = nextQuery.trim();
    if (!trimmed || trimmed === sess.query) return null;

    if (isWishlistSession(sess)) {
      const wId = sess.wishlist_id ?? '';
      const existing = wId ? this.wishlists.find((w) => w.id === wId) : undefined;
      if (!wId) return null;

      await unwrap(
        upsertWishlist({
          body: {
            id: wId,
            query: trimmed,
            auto_search: existing?.auto_search ?? true,
            filter_json: existing?.filter_json,
          },
        }),
      );
      const nextSess = await unwrap(openWishlistSearch({ path: { id: wId } }));
      this.frozenOrder = replaceIdInOrder(this.frozenOrder, sess.id, nextSess.id);
      if (this.frozenWishlistIds.has(sess.id)) {
        const nextWish = new Set(this.frozenWishlistIds);
        nextWish.delete(sess.id);
        nextWish.add(nextSess.id);
        this.frozenWishlistIds = nextWish;
      }
      this.clearSeen(sess.id);
      this.markSessionSeen(nextSess.id, nextSess.hit_count);
      await Promise.all([this.sessionsRes.refetch(), this.wishlistsRes.refetch()]);
      return nextSess;
    }

    const mode: NonNullable<StartSearchRequest['mode']> =
      sess.mode === 'buddy' || sess.mode === 'room' || sess.mode === 'user' ? sess.mode : 'global';
    const body: StartSearchRequest = { query: trimmed, mode };
    if (mode === 'room' && sess.room) body.room = sess.room;
    if (mode === 'user' && sess.username) body.username = sess.username;
    const nextSess = await unwrap(startSearch({ body }));
    this.frozenOrder = replaceIdInOrder(this.frozenOrder, sess.id, nextSess.id);
    this.hasSnapshotted = true;
    await unwrap(stopSearch({ path: { id: sess.id } })).catch(() => {});
    this.clearSeen(sess.id);
    this.markSessionSeen(nextSess.id, nextSess.hit_count);
    await Promise.all([this.sessionsRes.refetch(), this.historyRes.refetch()]);
    return nextSess;
  }

  async closeSession(id: string): Promise<boolean> {
    try {
      await unwrap(stopSearch({ path: { id } }));
      this.frozenOrder = this.frozenOrder.filter((x) => x !== id);
      this.clearSeen(id);
      await Promise.all([this.sessionsRes.refetch(), this.wishlistsRes.refetch()]);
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
      await Promise.all([this.wishlistsRes.refetch(), this.sessionsRes.refetch()]);
      return { ok: true, demotedSession: res.demoted_session };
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
      const demoteSession = Boolean(sess && sess.wishlist_id === existing.id);
      const res = await this.removeWishlist(existing.id, { demoteSession });
      if (res.ok) {
        toasts.push(`Removed "${existing.query}" from wishlists`, 'info');
        if (res.demotedSession && sess) {
          this.frozenOrder = replaceIdInOrder(this.frozenOrder, sess.id, res.demotedSession.id);
          if (this.activeSearchId === sess.id) {
            return { newActiveId: res.demotedSession.id };
          }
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
      await this.sessionsRes.refetch();
      if (sess) {
        const targetId = created.session_id || sess.id;
        this.frozenOrder = replaceIdInOrder(this.frozenOrder, sess.id, targetId);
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
      this.markSessionSeen(sess.id, sess.hit_count);
      await this.sessionsRes.refetch();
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
