import type {
  BrowseUpdatedEvent,
  ChatMessagePayload,
  ConfigUpdatedPayload,
  ConnStatusPayload,
  PeerDto,
  PrivateMessagePayload,
  SearchUpdatedPayload,
  SharesSummary,
  TransferPayload,
  TransfersTickPayload,
  WishlistDto,
} from './generated/types.gen';

export interface SseEventMap {
  'connection.status': ConnStatusPayload;
  'search.updated': SearchUpdatedPayload;
  'transfers.tick': TransfersTickPayload;
  'transfer.state': TransferPayload;
  'chat.message': ChatMessagePayload;
  'pm.message': PrivateMessagePayload;
  'shares.updated': SharesSummary;
  'browse.updated': BrowseUpdatedEvent;
  'peer.updated': PeerDto;
  'wishlist.updated': WishlistDto;
  'config.updated': ConfigUpdatedPayload;
}

export const SSE_EVENT_TYPES = [
  'connection.status',
  'search.updated',
  'transfers.tick',
  'transfer.state',
  'chat.message',
  'pm.message',
  'shares.updated',
  'browse.updated',
  'peer.updated',
  'wishlist.updated',
  'config.updated',
] as const satisfies ReadonlyArray<keyof SseEventMap>;

export function buildSseUrl(token: string): string {
  const base = '/api/v1/events';
  const trimmed = token.trim();
  if (!trimmed) {
    return base;
  }
  return `${base}?token=${encodeURIComponent(trimmed)}`;
}

export function parseSsePayload<K extends keyof SseEventMap>(
  _eventType: K,
  rawData: string,
): SseEventMap[K] | null {
  try {
    return JSON.parse(rawData) as SseEventMap[K];
  } catch {
    return null;
  }
}

export type SseListener<K extends keyof SseEventMap> = (payload: SseEventMap[K]) => void;
