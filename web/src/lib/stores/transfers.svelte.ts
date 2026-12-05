import { unwrap } from '../api/client';
import {
  clearDownloads,
  clearUploads,
  enqueueDownload,
  listDownloads,
  listUploads,
  pauseDownload,
  pauseUpload,
  removeDownload,
  removeUpload,
  resumeDownload,
  resumeUpload,
  retryDownload,
  retryUpload,
} from '../api/generated/sdk.gen';
import type {
  EnqueueDownloadInputBody,
  ListTransfersOutputBody,
  Snapshot,
  TransferPayload,
  TransferStateCounts,
} from '../api/generated/types.gen';
import { sse } from './sse.svelte';
import { toasts } from './toast.svelte';
import { applyTickPayloads, upsertTransferPayload } from './transferHelpers';

export interface TransferPageQuery {
  direction: 'download' | 'upload';
  state?: string;
  q?: string;
  grouped?: boolean;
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

function adjustStateCount(counts: TransferStateCounts, state: string, delta: number): void {
  if (state === 'queued') counts.queued = Math.max(0, counts.queued + delta);
  else if (state === 'transferring') counts.transferring = Math.max(0, counts.transferring + delta);
  else if (state === 'paused') counts.paused = Math.max(0, counts.paused + delta);
  else if (state === 'completed') counts.completed = Math.max(0, counts.completed + delta);
  else if (state === 'errored') counts.errored = Math.max(0, counts.errored + delta);
}

class TransfersStore {
  downloads = $state.raw<Snapshot[]>([]);
  uploads = $state.raw<Snapshot[]>([]);
  downloadCounts = $state<TransferStateCounts>(emptyStateCounts());
  uploadCounts = $state<TransferStateCounts>(emptyStateCounts());
  downloadTotal = $state<number>(0);
  downloadTotalUsers = $state<number>(0);
  uploadTotal = $state<number>(0);
  uploadTotalUsers = $state<number>(0);
  globalActiveDownloads = $state<number>(0);
  globalActiveUploads = $state<number>(0);
  loading = $state<boolean>(false);

  private activeQuery: TransferPageQuery = {
    direction: 'download',
    state: '',
    q: '',
    grouped: true,
    limit: 30,
    offset: 0,
  };
  private fetchSeq = 0;
  private bound = false;

  private canPrependPayload(dir: 'download' | 'upload', payload: TransferPayload): boolean {
    if (this.activeQuery.direction !== dir) {
      return false;
    }
    if ((this.activeQuery.offset ?? 0) > 0) {
      return false;
    }
    const q = (this.activeQuery.q ?? '').trim().toLowerCase();
    if (q && !payload.username.toLowerCase().includes(q)) {
      return false;
    }
    const st = this.activeQuery.state ?? '';
    return st === '' || st === 'all' || st === payload.state;
  }

  private applyPageResult(
    dir: 'download' | 'upload',
    res: ListTransfersOutputBody,
    q: string | undefined,
  ): void {
    const items = res.items ?? [];
    const counts = res.counts ?? emptyStateCounts();
    if (dir === 'download') {
      this.downloads = items;
      this.downloadCounts = counts;
      this.downloadTotal = res.total;
      this.downloadTotalUsers = res.total_users;
      if (!q?.trim()) {
        this.globalActiveDownloads = counts.transferring + counts.queued;
      }
    } else {
      this.uploads = items;
      this.uploadCounts = counts;
      this.uploadTotal = res.total;
      this.uploadTotalUsers = res.total_users;
      if (!q?.trim()) {
        this.globalActiveUploads = counts.transferring + counts.queued;
      }
    }
  }

  bindSse(): void {
    if (this.bound) {
      return;
    }
    this.bound = true;

    sse.on('transfers.tick', (tick) => {
      if (tick.downloads && tick.downloads.length > 0) {
        const allowPrepend =
          this.activeQuery.direction === 'download' &&
          (this.activeQuery.offset ?? 0) === 0 &&
          !(this.activeQuery.q ?? '').trim() &&
          (!this.activeQuery.state ||
            this.activeQuery.state === 'all' ||
            this.activeQuery.state === 'transferring');
        this.downloads = applyTickPayloads(this.downloads, tick.downloads, allowPrepend);
      }
      if (tick.uploads && tick.uploads.length > 0) {
        const allowPrepend =
          this.activeQuery.direction === 'upload' &&
          (this.activeQuery.offset ?? 0) === 0 &&
          !(this.activeQuery.q ?? '').trim() &&
          (!this.activeQuery.state ||
            this.activeQuery.state === 'all' ||
            this.activeQuery.state === 'transferring');
        this.uploads = applyTickPayloads(this.uploads, tick.uploads, allowPrepend);
      }
    });

    sse.on('transfer.state', (payload) => {
      const dir = payload.direction === 'upload' ? 'upload' : 'download';
      const list = dir === 'upload' ? this.uploads : this.downloads;
      const prev = list.find((item) => item.id === payload.id);
      const allowPrepend = this.canPrependPayload(dir, payload);
      const nextList = upsertTransferPayload(list, payload, allowPrepend);

      const counts = dir === 'upload' ? { ...this.uploadCounts } : { ...this.downloadCounts };
      const q = (this.activeQuery.q ?? '').trim().toLowerCase();
      const matchesUserFilter =
        this.activeQuery.direction !== dir || !q || payload.username.toLowerCase().includes(q);
      if (prev) {
        if (prev.state !== payload.state) {
          adjustStateCount(counts, prev.state, -1);
          adjustStateCount(counts, payload.state, 1);
        }
      } else if (matchesUserFilter) {
        counts.all += 1;
        adjustStateCount(counts, payload.state, 1);
      }

      if (dir === 'upload') {
        this.uploads = nextList;
        this.uploadCounts = counts;
        if (this.activeQuery.direction === 'download' || !q) {
          this.globalActiveUploads = counts.transferring + counts.queued;
        }
      } else {
        this.downloads = nextList;
        this.downloadCounts = counts;
        if (this.activeQuery.direction === 'upload' || !q) {
          this.globalActiveDownloads = counts.transferring + counts.queued;
        }
      }
    });
  }

  async loadPage(opts: TransferPageQuery): Promise<void> {
    this.activeQuery = { ...opts };
    const seq = ++this.fetchSeq;
    this.loading = true;
    try {
      const normalizedState =
        opts.state && opts.state !== 'all'
          ? (opts.state as 'queued' | 'transferring' | 'paused' | 'completed' | 'errored')
          : undefined;
      const trimmedUser = opts.q?.trim() || undefined;
      const mainQuery = {
        ...(normalizedState ? { state: normalizedState } : {}),
        ...(trimmedUser ? { q: trimmedUser } : {}),
        grouped: opts.grouped ?? true,
        limit: opts.limit ?? (opts.grouped === false ? 100 : 30),
        offset: opts.offset ?? 0,
      };
      const countQuery = {
        ...(trimmedUser ? { q: trimmedUser } : {}),
        grouped: false,
        limit: 1,
        offset: 0,
      };

      const [dlRes, ulRes] = await Promise.all([
        unwrap(
          listDownloads({
            query: opts.direction === 'download' ? mainQuery : countQuery,
          }),
        ),
        unwrap(
          listUploads({
            query: opts.direction === 'upload' ? mainQuery : countQuery,
          }),
        ),
      ]);
      if (seq !== this.fetchSeq) {
        return;
      }
      if (opts.direction === 'download') {
        this.applyPageResult('download', dlRes, trimmedUser);
        this.uploadCounts = ulRes.counts ?? emptyStateCounts();
        if (!trimmedUser) {
          this.globalActiveUploads = this.uploadCounts.transferring + this.uploadCounts.queued;
        }
      } else {
        this.applyPageResult('upload', ulRes, trimmedUser);
        this.downloadCounts = dlRes.counts ?? emptyStateCounts();
        if (!trimmedUser) {
          this.globalActiveDownloads =
            this.downloadCounts.transferring + this.downloadCounts.queued;
        }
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

  async enqueue(req: EnqueueDownloadInputBody): Promise<Snapshot | null> {
    try {
      const snap = await unwrap(enqueueDownload({ body: req }));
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
    if (direction === 'download') {
      if (op === 'pause') await unwrap(pauseDownload({ path: { id } }));
      else if (op === 'resume') await unwrap(resumeDownload({ path: { id } }));
      else if (op === 'retry') await unwrap(retryDownload({ path: { id } }));
      else
        await unwrap(
          removeDownload({ path: { id }, query: { delete_incomplete: deleteIncomplete } }),
        );
    } else {
      if (op === 'pause') await unwrap(pauseUpload({ path: { id } }));
      else if (op === 'resume') await unwrap(resumeUpload({ path: { id } }));
      else if (op === 'retry') await unwrap(retryUpload({ path: { id } }));
      else await unwrap(removeUpload({ path: { id } }));
    }
  }

  async action(
    direction: 'download' | 'upload',
    id: string,
    op: 'pause' | 'resume' | 'retry' | 'remove',
    deleteIncomplete = false,
  ): Promise<void> {
    try {
      await this.runTransferOp(direction, id, op, deleteIncomplete);
      await this.refresh();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : `Transfer ${op} failed`);
    }
  }

  async batchAction(
    direction: 'download' | 'upload',
    ids: string[],
    op: 'pause' | 'resume' | 'retry' | 'remove',
    deleteIncomplete = false,
  ): Promise<void> {
    if (ids.length === 0) return;
    const results = await Promise.allSettled(
      ids.map((id) => this.runTransferOp(direction, id, op, deleteIncomplete)),
    );
    await this.refresh();
    const failed = results.filter((r) => r.status === 'rejected').length;
    if (failed > 0) {
      toasts.error(`${failed} transfer ${op} action(s) failed`);
    }
  }

  async clear(
    direction: 'download' | 'upload',
    states?: string[],
    userQuery?: string,
  ): Promise<void> {
    try {
      const user = userQuery?.trim() || undefined;
      const body = {
        ...(states && states.length > 0 ? { states } : {}),
        ...(user ? { user } : {}),
      };
      if (direction === 'download') {
        await unwrap(clearDownloads({ body }));
      } else {
        await unwrap(clearUploads({ body }));
      }
      await this.refresh();
      toasts.success(`Cleared ${direction}s`);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Clear failed');
    }
  }
}

export const transfersStore = new TransfersStore();
