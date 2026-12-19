import { unwrap } from '../api/client';
import {
  connect as apiConnect,
  disconnect as apiDisconnect,
  getStatus,
} from '../api/generated/sdk.gen';
import type { StatusSnapshot } from '../api/generated/types.gen';
import { sse } from './sse.svelte';
import { toasts } from './toast.svelte';

const INITIAL_STATUS: StatusSnapshot = {
  state: 'disconnected',
  online: false,
  need_setup: false,
  shares_count: 0,
  shares_scanning: false,
  active_downloads: 0,
  active_uploads: 0,
  errored_downloads: 0,
  errored_uploads: 0,
  download_bps: 0,
  upload_bps: 0,
};

class StatusStore {
  data = $state<StatusSnapshot>({ ...INITIAL_STATUS });
  loading = $state<boolean>(false);
  actionBusy = $state<boolean>(false);
  private bound = false;

  bindSse(): void {
    if (this.bound) {
      return;
    }
    this.bound = true;

    sse.on('connection.status', (payload) => {
      this.data.state = payload.state;
      this.data.online = payload.state === 'online';
      if (payload.username !== undefined) {
        this.data.username = payload.username;
      }
      if (payload.server_addr !== undefined) {
        this.data.server_addr = payload.server_addr;
      }
      if (payload.listen_port !== undefined) {
        this.data.listen_port = payload.listen_port;
      }
      if (payload.error !== undefined) {
        this.data.error = payload.error;
      } else {
        delete this.data.error;
      }
    });

    sse.on('shares.updated', (summary) => {
      this.data.shares_count = summary.file_count;
      this.data.shares_scanning = summary.scanning;
    });

    sse.on('transfers.tick', (tick) => {
      this.data.download_bps = tick.download_bps;
      this.data.upload_bps = tick.upload_bps;
      this.data.active_downloads = tick.active_downloads;
      this.data.active_uploads = tick.active_uploads;
      this.data.errored_downloads = tick.errored_downloads;
      this.data.errored_uploads = tick.errored_uploads;
    });
  }

  async refresh(): Promise<void> {
    this.loading = true;
    try {
      this.data = await unwrap(getStatus());
    } finally {
      this.loading = false;
    }
  }

  async connect(): Promise<void> {
    this.actionBusy = true;
    try {
      await unwrap(apiConnect());
      await this.refresh();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to connect');
    } finally {
      this.actionBusy = false;
    }
  }

  async disconnect(): Promise<void> {
    this.actionBusy = true;
    try {
      await unwrap(apiDisconnect());
      await this.refresh();
    } catch (err) {
      toasts.error(err instanceof Error ? err.message : 'Failed to disconnect');
    } finally {
      this.actionBusy = false;
    }
  }
}

export const daemonStatus = new StatusStore();
