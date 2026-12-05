import type { Snapshot } from '../api/generated/types.gen';
import { dirnameVirtPath } from '../utils/format';

export interface TransferStateCounts {
  transferring: number;
  queued: number;
  paused: number;
  completed: number;
  errored: number;
}

export interface TransferFolderGroup {
  key: string;
  username: string;
  folder: string;
  items: Snapshot[];
  totalSize: number;
  bytesDone: number;
  speedBps: number;
  counts: TransferStateCounts;
}

export interface TransferUserGroup {
  username: string;
  folders: TransferFolderGroup[];
  fileCount: number;
  totalSize: number;
  bytesDone: number;
  speedBps: number;
  counts: TransferStateCounts;
}

function emptyCounts(): TransferStateCounts {
  return {
    transferring: 0,
    queued: 0,
    paused: 0,
    completed: 0,
    errored: 0,
  };
}

function recordState(counts: TransferStateCounts, state: string): void {
  if (state === 'transferring') counts.transferring++;
  else if (state === 'queued') counts.queued++;
  else if (state === 'paused') counts.paused++;
  else if (state === 'completed') counts.completed++;
  else if (state === 'errored') counts.errored++;
}

function groupPriority(counts: TransferStateCounts): number {
  if (counts.transferring > 0) return 3;
  if (counts.queued > 0) return 2;
  if (counts.errored > 0 || counts.paused > 0) return 1;
  return 0;
}

export function isAllCompletedGroup(counts: TransferStateCounts): boolean {
  return (
    counts.completed > 0 &&
    counts.transferring === 0 &&
    counts.queued === 0 &&
    counts.paused === 0 &&
    counts.errored === 0
  );
}

export function folderKey(username: string, folder: string): string {
  return `${username}\0${folder}`;
}

export function groupTransfersByUserAndFolder(items: ReadonlyArray<Snapshot>): TransferUserGroup[] {
  const userMap = new Map<
    string,
    {
      username: string;
      folderMap: Map<string, TransferFolderGroup>;
      fileCount: number;
      totalSize: number;
      bytesDone: number;
      speedBps: number;
      counts: TransferStateCounts;
    }
  >();

  for (const item of items) {
    const username = item.username || '(unknown)';
    const folder = dirnameVirtPath(item.virt_path) || '(root)';
    let ug = userMap.get(username);
    if (!ug) {
      ug = {
        username,
        folderMap: new Map(),
        fileCount: 0,
        totalSize: 0,
        bytesDone: 0,
        speedBps: 0,
        counts: emptyCounts(),
      };
      userMap.set(username, ug);
    }

    ug.fileCount++;
    ug.totalSize += item.size;
    ug.bytesDone += item.bytes_done;
    ug.speedBps += item.speed_bps;
    recordState(ug.counts, item.state);

    let fg = ug.folderMap.get(folder);
    if (!fg) {
      fg = {
        key: folderKey(username, folder),
        username,
        folder,
        items: [],
        totalSize: 0,
        bytesDone: 0,
        speedBps: 0,
        counts: emptyCounts(),
      };
      ug.folderMap.set(folder, fg);
    }

    fg.items.push(item);
    fg.totalSize += item.size;
    fg.bytesDone += item.bytes_done;
    fg.speedBps += item.speed_bps;
    recordState(fg.counts, item.state);
  }

  const out: TransferUserGroup[] = [];
  for (const ug of userMap.values()) {
    const folders = Array.from(ug.folderMap.values());
    for (const fg of folders) {
      fg.items.sort((a, b) => a.virt_path.localeCompare(b.virt_path, undefined, { numeric: true }));
    }
    folders.sort((a, b) => {
      const prioDiff = groupPriority(b.counts) - groupPriority(a.counts);
      if (prioDiff !== 0) return prioDiff;
      return a.folder.localeCompare(b.folder, undefined, { numeric: true });
    });
    out.push({
      username: ug.username,
      folders,
      fileCount: ug.fileCount,
      totalSize: ug.totalSize,
      bytesDone: ug.bytesDone,
      speedBps: ug.speedBps,
      counts: ug.counts,
    });
  }

  out.sort((a, b) => {
    const prioDiff = groupPriority(b.counts) - groupPriority(a.counts);
    if (prioDiff !== 0) return prioDiff;
    return a.username.localeCompare(b.username);
  });

  return out;
}
