import { describe, expect, test } from 'bun:test';
import { applyTickPayloads, upsertTransferPayload } from '../src/lib/stores/transferHelpers.ts';
import {
  groupTransfersByUserAndFolder,
  isAllCompletedGroup,
} from '../src/lib/stores/transferGrouping.ts';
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

    const blockedPrepend = applyTickPayloads([baseSnap], [{ ...tick, id: 'other-user-tx' }], false);
    expect(blockedPrepend.map((x) => x.id)).toEqual(['t1']);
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

    const noPrepend = upsertTransferPayload(
      [baseSnap],
      {
        id: 't3',
        direction: 'download',
        state: 'queued',
        username: 'carol',
        virt_path: 'music\\c.flac',
        size: 100,
        bytes_done: 0,
        speed_bps: 0,
        updated_at: 1796428800,
      },
      false,
    );
    expect(noPrepend.map((x) => x.id)).toEqual(['t1']);
  });

  test('groupTransfersByUserAndFolder aggregates user -> folder -> files', () => {
    const list: Snapshot[] = [
      {
        ...baseSnap,
        id: 'c1',
        username: 'bob',
        virt_path: 'Rock\\Album\\02.flac',
        state: 'completed',
        bytes_done: 1000,
        size: 1000,
      },
      {
        ...baseSnap,
        id: 'a2',
        username: 'alice',
        virt_path: 'Music\\LP\\02.flac',
        state: 'transferring',
        bytes_done: 400,
        size: 1000,
        speed_bps: 50000,
      },
      {
        ...baseSnap,
        id: 'a1',
        username: 'alice',
        virt_path: 'Music\\LP\\01.flac',
        state: 'completed',
        bytes_done: 1000,
        size: 1000,
      },
      {
        ...baseSnap,
        id: 'a3',
        username: 'alice',
        virt_path: 'Other\\01.flac',
        state: 'paused',
        bytes_done: 0,
        size: 500,
      },
    ];
    const grouped = groupTransfersByUserAndFolder(list);
    expect(grouped.map((u) => u.username)).toEqual(['bob', 'alice']);
    const alice = grouped[1]!;
    expect(alice.fileCount).toBe(3);
    expect(alice.bytesDone).toBe(1400);
    expect(alice.totalSize).toBe(2500);
    expect(alice.speedBps).toBe(50000);
    expect(alice.folders.map((f) => f.folder)).toEqual(['Music\\LP', 'Other']);
    expect(alice.folders[0]?.items.map((i) => i.id)).toEqual(['a1', 'a2']);
    expect(isAllCompletedGroup(alice.counts)).toBe(false);
    expect(isAllCompletedGroup(grouped[0]!.counts)).toBe(true);
  });
});
