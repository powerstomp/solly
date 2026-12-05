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
import type { EnqueueDownloadInputBody, Snapshot } from '../api/generated/types.gen';
import { sse } from './sse.svelte';
import { toasts } from './toast.svelte';
import { applyTickPayloads, upsertTransferPayload } from './transferHelpers';

class TransfersStore {
  downloads = $state.raw<Snapshot[]>([]);
  uploads = $state.raw<Snapshot[]>([]);
  loading = $state<boolean>(false);
  private bound = false;

  bindSse(): void {
    if (this.bound) {
      return;
    }
    this.bound = true;

    sse.on('transfers.tick', (tick) => {
      if (tick.downloads && tick.downloads.length > 0) {
        this.downloads = applyTickPayloads(this.downloads, tick.downloads);
      }
      if (tick.uploads && tick.uploads.length > 0) {
        this.uploads = applyTickPayloads(this.uploads, tick.uploads);
      }
    });

    sse.on('transfer.state', (payload) => {
      if (payload.direction === 'upload') {
        this.uploads = upsertTransferPayload(this.uploads, payload);
      } else {
        this.downloads = upsertTransferPayload(this.downloads, payload);
      }
    });
  }

  async refresh(): Promise<void> {
    this.loading = true;
    try {
      const [dlRes, ulRes] = await Promise.all([unwrap(listDownloads()), unwrap(listUploads())]);
      this.downloads = dlRes.items ?? [];
      this.uploads = ulRes.items ?? [];
    } finally {
      this.loading = false;
    }
  }

  async enqueue(req: EnqueueDownloadInputBody): Promise<Snapshot | null> {
    try {
      const snap = await unwrap(enqueueDownload({ body: req }));
      this.downloads = [snap, ...this.downloads.filter((d) => d.id !== snap.id)];
      toasts.success(`Queued download: ${req.virt_path.split(/[\\/]/).pop() ?? req.virt_path}`);
      return snap;
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to enqueue download');
      return null;
    }
  }

  async action(
    direction: 'download' | 'upload',
    id: string,
    op: 'pause' | 'resume' | 'retry' | 'remove',
    deleteIncomplete = false,
  ): Promise<void> {
    try {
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
      await this.refresh();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : `Transfer ${op} failed`);
    }
  }

  async clear(direction: 'download' | 'upload', states?: string[]): Promise<void> {
    try {
      const body = states && states.length > 0 ? { states } : {};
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
