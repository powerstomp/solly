import { PersistedState } from 'runed';
import { sse } from './sse.svelte';
import {
  canonicalizeServerRank,
  createDefaultLocalUiPreferences,
  normalizeLocalUiPreferences,
  type LocalUiPreferences,
  type SearchLayout,
  type ThemeMode,
  type TransfersLayout,
} from './rankHelpers';

class UiPreferencesStore {
  private readonly localRaw = new PersistedState<LocalUiPreferences>(
    'solly.ui_prefs',
    createDefaultLocalUiPreferences(),
  );
  private bound = false;

  private serverRank = $state<{ spec: string; cutoff: number }>(canonicalizeServerRank('', 1));

  readonly local = $derived(normalizeLocalUiPreferences(this.localRaw.current));
  readonly theme = $derived<ThemeMode>(this.local.theme);
  readonly searchLayout = $derived<SearchLayout>(this.local.searchLayout);
  readonly transfersLayout = $derived<TransfersLayout>(this.local.transfersLayout);
  readonly rankSpec = $derived(this.serverRank.spec);
  readonly rankCutoff = $derived(this.serverRank.cutoff);

  private updateLocal(patch: Partial<LocalUiPreferences>): void {
    this.localRaw.current = normalizeLocalUiPreferences({
      ...this.local,
      ...patch,
    });
  }

  private applyServerRank(spec?: string, cutoff?: number): void {
    const next = canonicalizeServerRank(spec, cutoff);
    if (next.spec === this.serverRank.spec && next.cutoff === this.serverRank.cutoff) {
      return;
    }
    this.serverRank = next;
  }

  bindSse(): void {
    if (this.bound) return;
    this.bound = true;
    sse.on('config.updated', (payload) => {
      this.applyServerRank(payload.search_rank_spec, payload.search_rank_cutoff);
    });
  }

  syncFromDaemon(cfg: { search_rank_spec?: string; search_rank_cutoff?: number }): void {
    this.applyServerRank(cfg.search_rank_spec, cfg.search_rank_cutoff);
  }

  setTheme(theme: ThemeMode): void {
    this.updateLocal({ theme });
  }

  setSearchLayout(layout: SearchLayout): void {
    this.updateLocal({ searchLayout: layout });
  }

  setTransfersLayout(layout: TransfersLayout): void {
    this.updateLocal({ transfersLayout: layout });
  }
}

export const uiPrefs = new UiPreferencesStore();
