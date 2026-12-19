import { SvelteSet } from 'svelte/reactivity';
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
  ListDownloadsData,
  ListTransfersOutputBody,
  Snapshot,
  TransferPayload,
  TransferStateCounts,
} from '../api/generated/types.gen';
import { sse } from './sse.svelte';
import { daemonStatus } from './status.svelte';
import { toasts } from './toast.svelte';
import { applyTickPayloads, upsertTransferPayload } from './transferHelpers';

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
  loading = $state<boolean>(false);
  error = $state<string>('');
  readonly busyIds = new SvelteSet<string>();
  readonly clearingKeys = new SvelteSet<string>();

  private activeQuery: TransferPageQuery = {
    direction: 'download',
    state: '',
    q: '',
    grouped: true,
    sort: 'status',
    dir: 'desc',
    limit: 30,
    offset: 0,
  };
  private fetchSeq = 0;
  private bound = false;
  private oppositeCountsLoaded = false;
  private lastCountUser = '';

  isBusy(id: string): boolean {
    return this.busyIds.has(id);
  }

  anyBusy(ids: ReadonlyArray<string>): boolean {
    for (const id of ids) {
      if (this.busyIds.has(id)) return true;
    }
    return false;
  }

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

  private applyPageResult(dir: 'download' | 'upload', res: ListTransfersOutputBody): void {
    const items = res.items ?? [];
    const counts = res.counts ?? emptyStateCounts();
    if (dir === 'download') {
      this.downloads = items;
      this.downloadCounts = counts;
      this.downloadTotal = res.total;
      this.downloadTotalUsers = res.total_users;
    } else {
      this.uploads = items;
      this.uploadCounts = counts;
      this.uploadTotal = res.total;
      this.uploadTotalUsers = res.total_users;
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
      } else {
        this.downloads = nextList;
        this.downloadCounts = counts;
      }
    });
  }

  private buildMainQuery(opts: TransferPageQuery): NonNullable<ListDownloadsData['query']> {
    const normalizedState = opts.state && opts.state !== 'all' ? opts.state : undefined;
    const trimmedUser = opts.q?.trim() || undefined;
    return {
      ...(normalizedState ? { state: normalizedState } : {}),
      ...(trimmedUser ? { q: trimmedUser } : {}),
      grouped: opts.grouped ?? true,
      ...(opts.sort ? { sort: opts.sort } : {}),
      ...(opts.dir ? { dir: opts.dir } : {}),
      limit: opts.limit ?? (opts.grouped === false ? 100 : 30),
      offset: opts.offset ?? 0,
    };
  }

  async loadPage(opts: TransferPageQuery): Promise<void> {
    this.activeQuery = { ...opts };
    const seq = ++this.fetchSeq;
    this.loading = true;
    this.error = '';
    try {
      const trimmedUser = opts.q?.trim() || undefined;
      const userFilterKey = trimmedUser ?? '';
      const needOpposite = !this.oppositeCountsLoaded || this.lastCountUser !== userFilterKey;
      const mainQuery = this.buildMainQuery(opts);
      const countQuery = {
        ...(trimmedUser ? { q: trimmedUser } : {}),
        grouped: false,
        limit: 1,
        offset: 0,
      };

      if (needOpposite) {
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
        if (seq !== this.fetchSeq) return;
        this.oppositeCountsLoaded = true;
        this.lastCountUser = userFilterKey;
        if (opts.direction === 'download') {
          this.applyPageResult('download', dlRes);
          this.uploadCounts = ulRes.counts ?? emptyStateCounts();
        } else {
          this.applyPageResult('upload', ulRes);
          this.downloadCounts = dlRes.counts ?? emptyStateCounts();
        }
      } else if (opts.direction === 'download') {
        const dlRes = await unwrap(listDownloads({ query: mainQuery }));
        if (seq !== this.fetchSeq) return;
        this.applyPageResult('download', dlRes);
      } else {
        const ulRes = await unwrap(listUploads({ query: mainQuery }));
        if (seq !== this.fetchSeq) return;
        this.applyPageResult('upload', ulRes);
      }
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

  async refreshDirection(direction: 'download' | 'upload'): Promise<void> {
    if (this.activeQuery.direction === direction) {
      await this.loadPage(this.activeQuery);
      return;
    }
    const trimmedUser = this.activeQuery.q?.trim() || undefined;
    const countQuery = {
      ...(trimmedUser ? { q: trimmedUser } : {}),
      grouped: false,
      limit: 1,
      offset: 0,
    };
    const res =
      direction === 'download'
        ? await unwrap(listDownloads({ query: countQuery }))
        : await unwrap(listUploads({ query: countQuery }));
    if (direction === 'download') {
      this.downloadCounts = res.counts ?? emptyStateCounts();
    } else {
      this.uploadCounts = res.counts ?? emptyStateCounts();
    }
  }

  async refresh(): Promise<void> {
    await this.loadPage(this.activeQuery);
  }

  async enqueue(req: EnqueueDownloadInputBody): Promise<Snapshot | null> {
    try {
      const snap = await unwrap(enqueueDownload({ body: req }));
      void daemonStatus.refresh().catch(() => {});
      await this.refreshDirection('download');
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
    await this.refreshDirection('download');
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
    if (this.busyIds.has(id)) return;
    this.busyIds.add(id);
    try {
      await this.runTransferOp(direction, id, op, deleteIncomplete);
      void daemonStatus.refresh().catch(() => {});
      await this.refreshDirection(direction);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : `Transfer ${op} failed`);
    } finally {
      this.busyIds.delete(id);
    }
  }

  async batchAction(
    direction: 'download' | 'upload',
    ids: string[],
    op: 'pause' | 'resume' | 'retry' | 'remove',
    deleteIncomplete = false,
  ): Promise<void> {
    const todo = ids.filter((id) => !this.busyIds.has(id));
    if (todo.length === 0) return;
    for (const id of todo) this.busyIds.add(id);
    try {
      const results = await Promise.allSettled(
        todo.map((id) => this.runTransferOp(direction, id, op, deleteIncomplete)),
      );
      void daemonStatus.refresh().catch(() => {});
      await this.refreshDirection(direction);
      const failed = results.filter((r) => r.status === 'rejected').length;
      if (failed > 0) {
        toasts.error(`${failed} transfer ${op} action(s) failed`);
      }
    } finally {
      for (const id of todo) this.busyIds.delete(id);
    }
  }

  async clear(
    direction: 'download' | 'upload',
    states?: string[],
    userQuery?: string,
  ): Promise<void> {
    const clearKey = `${direction}:${(states ?? []).join(',')}`;
    if (this.clearingKeys.has(clearKey)) return;
    this.clearingKeys.add(clearKey);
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
      void daemonStatus.refresh().catch(() => {});
      await this.refreshDirection(direction);
      toasts.success(`Cleared ${direction}s`);
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Clear failed');
    } finally {
      this.clearingKeys.delete(clearKey);
    }
  }
}

export const transfersStore = new TransfersStore();
