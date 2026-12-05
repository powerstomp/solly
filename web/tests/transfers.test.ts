import { describe, expect, test } from 'bun:test';
import { applyTickPayloads, upsertTransferPayload } from '../src/lib/stores/transferHelpers.ts';
import type { Snapshot, TransferPayload } from '../src/lib/api/generated/types.gen.ts';

const baseSnap: Snapshot = {
  id: 't1',
  dir: 0,
  direction: 'download',
  state: 'queued',
  state_code: 0,
  username: 'alice',
  virt_path: 'music\\track.flac',
  local_path: '/dl/track.flac',
  size: 1000,
  bytes_done: 0,
  speed_bps: 0,
  queue_pos: 3,
  created_at: '2026-12-05T00:00:00Z',
  updated_at: '2026-12-05T00:00:00Z',
};

describe('transfer store helpers', () => {
  test('applyTickPayloads patches matching transfer and preserves created_at', () => {
    const tick: TransferPayload = {
      id: 't1',
      direction: 'download',
      state: 'transferring',
      username: 'alice',
      virt_path: 'music\\track.flac',
      size: 1000,
      bytes_done: 500,
      speed_bps: 125000,
      updated_at: 1796428800,
    };

    const next = applyTickPayloads([baseSnap], [tick]);
    expect(next).toHaveLength(1);
    expect(next[0]?.bytes_done).toBe(500);
    expect(next[0]?.speed_bps).toBe(125000);
    expect(next[0]?.state).toBe('transferring');
    expect(next[0]?.state_code).toBe(1);
    expect(next[0]?.created_at).toBe('2026-12-05T00:00:00Z');
    expect(next[0]?.local_path).toBe('/dl/track.flac');
  });

  test('upsertTransferPayload prepends new transfer and updates existing', () => {
    const added = upsertTransferPayload([baseSnap], {
      id: 't2',
      direction: 'download',
      state: 'errored',
      username: 'bob',
      virt_path: 'music\\other.mp3',
      size: 200,
      bytes_done: 10,
      speed_bps: 0,
      error: 'UploadDenied',
      updated_at: 1796428800,
    });
    expect(added.map((x) => x.id)).toEqual(['t2', 't1']);
    expect(added[0]?.error).toBe('UploadDenied');
    expect(added[0]?.state_code).toBe(4);
  });
});
