import { activeElement } from 'runed';
import { createSubscriber } from 'svelte/reactivity';
import type { RouteId } from './routerHelpers';

export const ROUTE_NAV_ITEMS: ReadonlyArray<{ id: RouteId; label: string }> = [
  { id: 'search', label: 'Search' },
  { id: 'transfers', label: 'Transfers' },
  { id: 'browse', label: 'Browse' },
  { id: 'chat', label: 'Chat' },
  { id: 'wishlists', label: 'Wishlists' },
  { id: 'shares', label: 'Shares' },
  { id: 'peers', label: 'Peers' },
  { id: 'settings', label: 'Settings' },
];

export function routeLabel(id: RouteId): string {
  return ROUTE_NAV_ITEMS.find((item) => item.id === id)?.label ?? 'solly';
}

class LayoutStore {
  private mq = typeof window !== 'undefined' ? window.matchMedia('(max-width: 760px)') : null;
  private subscribeMq: (() => void) | undefined;
  navOpen = $state<boolean>(false);

  constructor() {
    if (this.mq) {
      const mq = this.mq;
      this.subscribeMq = createSubscriber((update) => {
        const onChange = () => {
          if (!mq.matches) {
            this.navOpen = false;
          }
          update();
        };
        mq.addEventListener('change', onChange);
        return () => {
          mq.removeEventListener('change', onChange);
        };
      });
    }
  }

  get isMobile(): boolean {
    this.subscribeMq?.();
    return this.mq?.matches ?? false;
  }

  toggleNav(): void {
    this.navOpen = !this.navOpen;
  }

  closeNav(): void {
    this.navOpen = false;
  }

  /** True when focus is inside a text input, textarea, select, or contenteditable element. */
  get isTyping(): boolean {
    const el = activeElement.current;
    if (!(el instanceof HTMLElement)) return false;
    const tag = el.tagName;
    return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el.isContentEditable;
  }
}

export const layout = new LayoutStore();
