import type { Snapshot, TransferPayload, TransfersTickPayload } from '../api/generated/types.gen';

const STATE_CODES: Record<string, number> = {
  queued: 0,
  transferring: 1,
  paused: 2,
  completed: 3,
  errored: 4,
};

export function payloadToSnapshot(p: TransferPayload, existing?: Snapshot): Snapshot {
  const updatedIso =
    p.updated_at > 0
      ? new Date(p.updated_at > 1e12 ? p.updated_at : p.updated_at * 1000).toISOString()
      : (existing?.updated_at ?? new Date().toISOString());

  const snap: Snapshot = {
    id: p.id,
    dir: p.direction === 'upload' ? 1 : 0,
    direction: p.direction,
    state: p.state,
    state_code: STATE_CODES[p.state] ?? existing?.state_code ?? 0,
    username: p.username,
    virt_path: p.virt_path,
    local_path: p.local_path ?? existing?.local_path ?? '',
    size: p.size,
    bytes_done: p.bytes_done,
    speed_bps: p.speed_bps,
    queue_pos: p.queue_pos ?? existing?.queue_pos ?? 0,
    created_at: existing?.created_at ?? updatedIso,
    updated_at: updatedIso,
  };
  if (p.error !== undefined && p.error !== '') {
    snap.error = p.error;
  }
  return snap;
}

export function upsertTransferPayload(
  list: Snapshot[],
  payload: TransferPayload,
  allowPrepend = true,
): Snapshot[] {
  const idx = list.findIndex((item) => item.id === payload.id);
  if (idx >= 0) {
    const next = list.slice();
    next[idx] = payloadToSnapshot(payload, next[idx]);
    return next;
  }
  if (!allowPrepend) {
    return list;
  }
  return [payloadToSnapshot(payload), ...list];
}

export function applyTickPayloads(
  list: Snapshot[],
  ticks: Array<TransferPayload> | null | undefined,
  allowPrepend = true,
): Snapshot[] {
  if (!ticks || ticks.length === 0) {
    return list;
  }
  const byId = new Map<string, TransferPayload>();
  for (const t of ticks) {
    byId.set(t.id, t);
  }
  const next = list.map((item) => {
    const tick = byId.get(item.id);
    if (!tick) {
      return item;
    }
    byId.delete(item.id);
    return payloadToSnapshot(tick, item);
  });
  if (allowPrepend) {
    for (const remaining of byId.values()) {
      next.unshift(payloadToSnapshot(remaining));
    }
  }
  return next;
}

export function splitTickDirections(tick: TransfersTickPayload): {
  downloads: Array<TransferPayload>;
  uploads: Array<TransferPayload>;
} {
  return {
    downloads: tick.downloads ?? [],
    uploads: tick.uploads ?? [],
  };
}
