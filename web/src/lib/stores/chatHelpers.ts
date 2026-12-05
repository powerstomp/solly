import type { ChatMessageDto } from '../api/generated/types.gen';

/**
 * Backend returns chat history newest-first for cursor pagination (`before_id`).
 * Reverse into chronological `[oldest ... newest]` order without mutating the input array.
 */
export function toChronologicalPage(descItems: ReadonlyArray<ChatMessageDto>): ChatMessageDto[] {
  if (descItems.length === 0) {
    return [];
  }
  return [...descItems].reverse();
}

/**
 * Prepends an older newest-first page ahead of already-loaded chronological messages,
 * preserving oldest-to-newest order and skipping duplicate message IDs.
 */
export function prependOlderPage(
  existing: ReadonlyArray<ChatMessageDto>,
  olderDesc: ReadonlyArray<ChatMessageDto>,
): ChatMessageDto[] {
  const older = toChronologicalPage(olderDesc);
  if (older.length === 0) {
    return [...existing];
  }
  const seen = new Set(existing.map((m) => m.id));
  const unseen = older.filter((m) => !seen.has(m.id));
  return unseen.length === 0 ? [...existing] : [...unseen, ...existing];
}

/**
 * Appends a live or newly sent message at the bottom if its ID is not already present.
 */
export function appendLiveMessage(
  existing: ReadonlyArray<ChatMessageDto>,
  msg: ChatMessageDto,
): ChatMessageDto[] {
  if (existing.some((m) => m.id === msg.id)) {
    return [...existing];
  }
  return [...existing, msg];
}
