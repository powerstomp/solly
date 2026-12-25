import { SvelteMap, SvelteSet } from 'svelte/reactivity';
import type { TransferSortCol, TransferStateFilter } from './transfers.svelte';

export type SearchSortCol =
  | ''
  | 'rank'
  | 'size'
  | 'bitrate'
  | 'quality'
  | 'duration'
  | 'filename'
  | 'dir'
  | 'ext'
  | 'username'
  | 'user'
  | 'country'
  | 'speed'
  | 'queue';

export type SearchFilterPreset = '' | 'lossless' | 'flac' | 'mp3-hq' | 'mp3' | 'other-lossy';

class ViewStateStore {
  private readonly scrollPositions = new Map<string, number>();

  getScroll(key: string): number {
    return this.scrollPositions.get(key) ?? 0;
  }

  setScroll(key: string, top: number): void {
    if (!key) return;
    this.scrollPositions.set(key, Math.max(0, top));
  }

  clearScroll(key: string): void {
    if (!key) return;
    this.scrollPositions.delete(key);
  }

  readonly search = $state({
    filterQInput: '',
    filterPreset: '' as SearchFilterPreset,
    freeSlotOnly: false,
    requireLogOnly: false,
    hidePrivateOnly: false,
    sortBy: 'rank' as SearchSortCol,
    sortDir: 'desc' as 'asc' | 'desc',
    offset: 0,
    collapsedUsers: new SvelteSet<string>(),
    folderOverrides: new SvelteMap<string, boolean>(),
  });

  readonly transfers = $state({
    direction: 'download' as 'download' | 'upload',
    stateFilter: 'all' as TransferStateFilter,
    userInput: '',
    sortBy: 'status' as TransferSortCol,
    sortDir: 'desc' as 'asc' | 'desc',
    offset: 0,
    collapsedUsers: new SvelteSet<string>(),
    folderOverrides: new SvelteMap<string, boolean>(),
  });
}

export const viewState = new ViewStateStore();

/**
 * Shared scroll-position tracker for scrollable route/tab containers.
 */
export function createScrollMemory(onRestored?: (top: number) => void) {
  let activeEl: HTMLElement | null = null;
  let restoredKey = '';

  return {
    save(key: string, el: HTMLElement | null): void {
      if (key && restoredKey === key && el) {
        viewState.setScroll(key, el.scrollTop);
      }
    },
    sync(el: HTMLElement | null, key: string, hasContent: boolean): void {
      activeEl = el;
      if (!el || !key) {
        restoredKey = '';
        return;
      }
      if (restoredKey === key || !hasContent) return;
      restoredKey = key;
      const target = viewState.getScroll(key);
      queueMicrotask(() => {
        if (activeEl === el && restoredKey === key) {
          el.scrollTop = target;
          onRestored?.(target);
        }
      });
    },
  };
}
