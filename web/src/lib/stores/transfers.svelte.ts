import { unwrap } from '../api/client';
import {
  clearTransfers,
  enqueueDownload,
  listTransfers,
  pauseTransfer,
  removeTransfer,
  resumeTransfer,
  retryErroredTransfers,
  retryTransfer,
} from '../api/generated/sdk.gen';
import type {
  EnqueueDownloadInputBody,
  ListTransfersOutputBody,
  TransferDto,
  TransferStateCounts,
} from '../api/generated/types.gen';
import { BusySet } from '../utils/busy.svelte';
import { sse } from './sse.svelte';
import { daemonStatus } from './status.svelte';
import { toasts } from './toast.svelte';
import { patchTickPayloads } from './transferHelpers';

export type TransferSortCol = 'status' | 'created' | 'recent' | 'user';
export type TransferStateFilter =
  '' | 'all' | 'queued' | 'transferring' | 'paused' | 'completed' | 'errored';

export interface TransferPageQuery {
  direction: 'download' | 'upload';
  state?: TransferStateFilter;
  q?: string;
  grouped?: boolean;
  sort?: TransferSortCol;
  dir?: 'asc' | 'desc';
  limit?: number;
  offset?: number;
}

function emptyStateCounts(): TransferStateCounts {
  return {
    all: 0,
    transferring: 0,
    queued: 0,
    paused: 0,
    completed: 0,
    errored: 0,
  };
}

class TransfersStore {
  downloads = $state.raw<TransferDto[]>([]);
  uploads = $state.raw<TransferDto[]>([]);
  downloadCounts = $state<TransferStateCounts>(emptyStateCounts());
  uploadCounts = $state<TransferStateCounts>(emptyStateCounts());
  downloadTotal = $state<number>(0);
  downloadTotalUsers = $state<number>(0);
  uploadTotal = $state<number>(0);
  uploadTotalUsers = $state<number>(0);
  loading = $state<boolean>(false);
  error = $state<string>('');
  private readonly busyIds = new BusySet();
  readonly clearingKeys = new BusySet();

  private activeQuery: TransferPageQuery = {
    direction: 'download',
    state: 'all',
    q: '',
    grouped: true,
    sort: 'status',
    dir: 'desc',
    limit: 30,
    offset: 0,
  };
  private fetchSeq = 0;
  private bound = false;
  private refreshTimer: ReturnType<typeof setTimeout> | null = null;

  isBusy(id: string): boolean {
    return this.busyIds.has(id);
  }

  anyBusy(ids: ReadonlyArray<string>): boolean {
    return this.busyIds.any(ids);
  }

  private applyPageResult(dir: 'download' | 'upload', res: ListTransfersOutputBody): void {
    const items = res.items;
    if (dir === 'download') {
      this.downloads = items;
      this.downloadTotal = res.total;
      this.downloadTotalUsers = res.total_users;
    } else {
      this.uploads = items;
      this.uploadTotal = res.total;
      this.uploadTotalUsers = res.total_users;
    }
    this.downloadCounts = res.download_counts;
    this.uploadCounts = res.upload_counts;
  }

  private scheduleRefresh(): void {
    if (this.refreshTimer !== null) return;
    this.refreshTimer = setTimeout(() => {
      this.refreshTimer = null;
      void this.refresh().catch(() => {});
    }, 150);
  }

  bindSse(): void {
    if (this.bound) return;
    this.bound = true;

    sse.on('transfers.tick', (tick) => {
      this.downloads = patchTickPayloads(this.downloads, tick.downloads);
      this.uploads = patchTickPayloads(this.uploads, tick.uploads);
    });

    sse.on('transfer.state', () => {
      this.scheduleRefresh();
    });
  }

  async loadPage(opts: TransferPageQuery): Promise<void> {
    this.activeQuery = { ...opts };
    const seq = ++this.fetchSeq;
    this.loading = true;
    this.error = '';
    try {
      const state = opts.state && opts.state !== 'all' ? opts.state : undefined;
      const q = opts.q?.trim() || undefined;
      const res = await unwrap(
        listTransfers({
          path: { direction: opts.direction },
          query: {
            ...(state ? { state } : {}),
            ...(q ? { q } : {}),
            grouped: opts.grouped ?? true,
            ...(opts.sort ? { sort: opts.sort } : {}),
            ...(opts.dir ? { dir: opts.dir } : {}),
            limit: opts.limit ?? (opts.grouped === false ? 100 : 30),
            offset: opts.offset ?? 0,
          },
        }),
      );
      if (seq !== this.fetchSeq) return;
      this.applyPageResult(opts.direction, res);
    } catch (err) {
      if (seq === this.fetchSeq) {
        this.error = err instanceof Error ? err.message : 'Failed to load transfers';
      }
    } finally {
      if (seq === this.fetchSeq) {
        this.loading = false;
      }
    }
  }

  async refresh(): Promise<void> {
    await this.loadPage(this.activeQuery);
  }

  async refreshDirection(_direction: 'download' | 'upload'): Promise<void> {
    await this.refresh();
  }

  async enqueue(req: EnqueueDownloadInputBody): Promise<TransferDto | null> {
    try {
      const snap = await unwrap(enqueueDownload({ body: req }));
      void daemonStatus.refresh().catch(() => {});
      await this.refresh();
      toasts.success(`Queued download: ${req.virt_path.split(/[\\/]/).pop() ?? req.virt_path}`);
      return snap;
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to enqueue download');
      return null;
    }
  }

  async enqueueBatch(reqs: EnqueueDownloadInputBody[], label?: string): Promise<number> {
    if (reqs.length === 0) return 0;
    const results = await Promise.allSettled(reqs.map((body) => unwrap(enqueueDownload({ body }))));
    const queued = results.filter((r) => r.status === 'fulfilled').length;
    const failed = results.length - queued;
    void daemonStatus.refresh().catch(() => {});
    await this.refresh();
    if (queued > 0) {
      const target = label ? ` from ${label}` : '';
      toasts.success(`Queued ${queued} file${queued === 1 ? '' : 's'}${target}`);
    }
    if (failed > 0) {
      toasts.error(`Failed to queue ${failed} file${failed === 1 ? '' : 's'}`);
    }
    return queued;
  }

  private async runTransferOp(
    direction: 'download' | 'upload',
    id: string,
    op: 'pause' | 'resume' | 'retry' | 'remove',
    deleteIncomplete: boolean,
  ): Promise<void> {
    const path = { direction, id };
    if (op === 'pause') await unwrap(pauseTransfer({ path }));
    else if (op === 'resume') await unwrap(resumeTransfer({ path }));
    else if (op === 'retry') await unwrap(retryTransfer({ path }));
    else
      await unwrap(
        removeTransfer({
          path,
          query: direction === 'download' ? { delete_incomplete: deleteIncomplete } : undefined,
        }),
      );
  }

  async action(
    direction: 'download' | 'upload',
    id: string,
    op: 'pause' | 'resume' | 'retry' | 'remove',
    deleteIncomplete = false,
  ): Promise<void> {
    await this.busyIds.run(id, async () => {
      try {
        await this.runTransferOp(direction, id, op, deleteIncomplete);
        void daemonStatus.refresh().catch(() => {});
        await this.refresh();
      } catch (err) {
        toasts.error(err instanceof Error ? err.message : `Transfer ${op} failed`);
      }
    });
  }

  async batchAction(
    direction: 'download' | 'upload',
    ids: string[],
    op: 'pause' | 'resume' | 'retry' | 'remove',
    deleteIncomplete = false,
  ): Promise<void> {
    await this.busyIds.runMany(ids, async (todo) => {
      const results = await Promise.allSettled(
        todo.map((id) => this.runTransferOp(direction, id, op, deleteIncomplete)),
      );
      void daemonStatus.refresh().catch(() => {});
      await this.refresh();
      const failed = results.filter((r) => r.status === 'rejected').length;
      if (failed > 0) {
        toasts.error(`${failed} transfer ${op} action(s) failed`);
      }
    });
  }

  async retryErrored(direction: TransferDto['direction'], userQuery?: string): Promise<void> {
    const key = `${direction}:retry-errored`;
    await this.clearingKeys.run(key, async () => {
      try {
        const user = userQuery?.trim() || undefined;
        const res = await unwrap(
          retryErroredTransfers({
            path: { direction },
            body: user ? { user } : {},
          }),
        );
        void daemonStatus.refresh().catch(() => {});
        await this.refresh();
        if (res.retried > 0) {
          toasts.success(`Retried ${res.retried} ${direction}${res.retried === 1 ? '' : 's'}`);
        } else {
          toasts.push(`No errored ${direction}s to retry`);
        }
      } catch (err) {
        toasts.error(err instanceof Error ? err.message : 'Retry failed');
      }
    });
  }

  async clear(
    direction: TransferDto['direction'],
    states?: TransferDto['state'][],
    userQuery?: string,
  ): Promise<void> {
    const clearKey = `${direction}:${(states ?? []).join(',')}`;
    await this.clearingKeys.run(clearKey, async () => {
      try {
        const user = userQuery?.trim() || undefined;
        await unwrap(
          clearTransfers({
            path: { direction },
            body: {
              ...(states && states.length > 0 ? { states } : {}),
              ...(user ? { user } : {}),
            },
          }),
        );
        void daemonStatus.refresh().catch(() => {});
        await this.refresh();
        toasts.success(`Cleared ${direction}s`);
      } catch (err) {
        toasts.error(err instanceof Error ? err.message : 'Clear failed');
      }
    });
  }
}

export const transfersStore = new TransfersStore();
