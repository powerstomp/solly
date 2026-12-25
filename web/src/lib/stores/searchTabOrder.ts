import type { SearchSessionDto } from '../api/generated/types.gen';

export function isWishlistSessionDto(
  sess: Pick<SearchSessionDto, 'mode' | 'wishlist_id'>,
): boolean {
  return Boolean(sess.wishlist_id) || sess.mode === 'wishlist';
}

function compareNewestFirst(
  a: Pick<SearchSessionDto, 'id' | 'created_at'>,
  b: Pick<SearchSessionDto, 'id' | 'created_at'>,
): number {
  const ta = Date.parse(a.created_at || '');
  const tb = Date.parse(b.created_at || '');
  if (Number.isFinite(ta) && Number.isFinite(tb) && ta !== tb) {
    return tb - ta;
  }
  return b.id.localeCompare(a.id);
}

/**
 * Computes the initial tab order when entering the Search view:
 *   [non-wishlist: newest -> oldest] | [wishlist: unseen preferred -> unseen -> rest (newest -> oldest in each)]
 */
export function computeSearchTabOrder(
  sessions: ReadonlyArray<SearchSessionDto>,
  hasUnseen: (sess: SearchSessionDto) => boolean,
  hasUnseenPreferred: (sess: SearchSessionDto) => boolean,
): { order: string[]; wishlistIds: Set<string> } {
  const manual: SearchSessionDto[] = [];
  const wishlists: SearchSessionDto[] = [];
  const wishlistIds = new Set<string>();

  for (const s of sessions) {
    if (isWishlistSessionDto(s)) {
      wishlists.push(s);
      wishlistIds.add(s.id);
    } else {
      manual.push(s);
    }
  }

  manual.sort(compareNewestFirst);

  const wishlistBucket = (s: SearchSessionDto): number => {
    if (hasUnseenPreferred(s)) return 0;
    if (hasUnseen(s)) return 1;
    return 2;
  };

  wishlists.sort((a, b) => {
    const ba = wishlistBucket(a);
    const bb = wishlistBucket(b);
    if (ba !== bb) return ba - bb;
    return compareNewestFirst(a, b);
  });

  return {
    order: [...manual.map((s) => s.id), ...wishlists.map((s) => s.id)],
    wishlistIds,
  };
}

/**
 * Applies a frozen tab order to the current sessions list.
 * Existing tabs stay in their exact snapshotted positions; new tabs appear at the front (newest first).
 */
export function applyFrozenTabOrder(
  frozenOrder: ReadonlyArray<string>,
  sessions: ReadonlyArray<SearchSessionDto>,
): SearchSessionDto[] {
  if (sessions.length === 0) return [];
  if (frozenOrder.length === 0) return [...sessions].sort(compareNewestFirst);

  const byId = new Map<string, SearchSessionDto>();
  for (const s of sessions) {
    byId.set(s.id, s);
  }

  const known = new Set<string>();
  const kept: SearchSessionDto[] = [];
  for (const id of frozenOrder) {
    const s = byId.get(id);
    if (s) {
      kept.push(s);
      known.add(id);
    }
  }

  const added = sessions.filter((s) => !known.has(s.id)).sort(compareNewestFirst);
  return [...added, ...kept];
}

export function replaceIdInOrder(
  order: ReadonlyArray<string>,
  oldId: string,
  newId: string,
): string[] {
  if (oldId === newId) return [...order];
  const filtered = order.filter((id) => id !== newId);
  const idx = filtered.indexOf(oldId);
  if (idx < 0) return [newId, ...filtered];
  const next = filtered.slice();
  next[idx] = newId;
  return next;
}
