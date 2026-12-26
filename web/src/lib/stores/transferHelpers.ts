import type { TransferDto, TransferPayload } from '../api/generated/types.gen';

function payloadToSnapshot(p: TransferPayload, existing: TransferDto): TransferDto {
  const updatedIso = p.updated_at || existing.updated_at;

  const snap: TransferDto = {
    ...existing,
    state: p.state,
    size: p.size,
    bytes_done: p.bytes_done,
    speed_bps: p.speed_bps,
    queue_pos: p.queue_pos,
    updated_at: updatedIso,
  };
  if (p.error !== undefined && p.error !== '') {
    snap.error = p.error;
  } else {
    delete snap.error;
  }
  return snap;
}

/**
 * Patches in-flight transfer scalars for rows already present in `list`.
 * Never prepends or reorders — the server owns list membership, order, and counts.
 */
export function patchTickPayloads(
  list: TransferDto[],
  ticks: Array<TransferPayload> | null | undefined,
): TransferDto[] {
  if (!ticks || ticks.length === 0 || list.length === 0) {
    return list;
  }
  const byId = new Map<string, TransferPayload>();
  for (const t of ticks) {
    byId.set(t.id, t);
  }
  let changed = false;
  const next = list.slice();
  for (let i = 0; i < list.length; i++) {
    const item = list[i]!;
    const tick = byId.get(item.id);
    if (!tick) {
      continue;
    }
    changed = true;
    next[i] = payloadToSnapshot(tick, item);
  }
  return changed ? next : list;
}
