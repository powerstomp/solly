import { describe, expect, test } from 'bun:test';
import { patchTickPayloads } from '../src/lib/stores/transferHelpers.ts';
import {
  groupTransfersByUserAndFolder,
  isAllCompletedGroup,
} from '../src/lib/stores/transferGrouping.ts';
import type { TransferDto, TransferPayload } from '../src/lib/api/generated/types.gen.ts';

const baseSnap: TransferDto = {
  id: 't1',
  direction: 'download',
  state: 'queued',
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
  test('patchTickPayloads patches matching transfer, preserves created_at, and never prepends', () => {
    const tick: TransferPayload = {
      id: 't1',
      direction: 'download',
      state: 'transferring',
      username: 'alice',
      virt_path: 'music\\track.flac',
      local_path: '',
      size: 1000,
      bytes_done: 500,
      speed_bps: 125000,
      queue_pos: 0,
      updated_at: '2026-12-05T00:00:00Z',
    };

    const next = patchTickPayloads([baseSnap], [tick]);
    expect(next).toHaveLength(1);
    expect(next[0]?.bytes_done).toBe(500);
    expect(next[0]?.speed_bps).toBe(125000);
    expect(next[0]?.state).toBe('transferring');
    expect(next[0]?.created_at).toBe('2026-12-05T00:00:00Z');
    expect(next[0]?.local_path).toBe('/dl/track.flac');

    const unknownTick = patchTickPayloads([baseSnap], [{ ...tick, id: 'other-user-tx' }]);
    expect(unknownTick.map((x) => x.id)).toEqual(['t1']);

    const errored = patchTickPayloads(
      [{ ...baseSnap, error: 'old' }],
      [
        {
          ...tick,
          state: 'errored',
          error: 'UploadDenied',
          updated_at: '2026-12-06T01:02:03Z',
        },
      ],
    );
    expect(errored[0]?.error).toBe('UploadDenied');
    expect(errored[0]?.state).toBe('errored');
    expect(errored[0]?.updated_at).toBe('2026-12-06T01:02:03Z');

    const emptyTs = patchTickPayloads([baseSnap], [{ ...tick, updated_at: '' }]);
    expect(emptyTs[0]?.updated_at).toBe('2026-12-05T00:00:00Z');
  });

  test('groupTransfersByUserAndFolder aggregates user -> folder -> files in stable order', () => {
    const list: TransferDto[] = [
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
