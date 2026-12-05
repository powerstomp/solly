export type ToastKind = 'info' | 'success' | 'error';

export interface ToastItem {
  id: number;
  kind: ToastKind;
  message: string;
}

class ToastStore {
  items = $state<ToastItem[]>([]);
  private nextId = 1;

  push(message: string, kind: ToastKind = 'info', durationMs = 4000): void {
    const id = this.nextId++;
    this.items.push({ id, kind, message });
    if (durationMs > 0) {
      setTimeout(() => this.dismiss(id), durationMs);
    }
  }

  success(message: string): void {
    this.push(message, 'success', 3500);
  }

  error(message: string): void {
    this.push(message, 'error', 6000);
  }

  dismiss(id: number): void {
    const idx = this.items.findIndex((item) => item.id === id);
    if (idx >= 0) {
      this.items.splice(idx, 1);
    }
  }
}

export const toasts = new ToastStore();
