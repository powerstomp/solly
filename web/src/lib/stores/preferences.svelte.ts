import { PersistedState } from 'runed';
import { unwrap } from '../api/client';
import { patchConfig } from '../api/generated/sdk.gen';
import { sse } from './sse.svelte';
import {
  canonicalizeServerRank,
  createDefaultLocalUiPreferences,
  extractLegacySearchRank,
  isCustomSearchRank,
  normalizeLocalUiPreferences,
  serializeRankSpec,
  type LocalUiPreferences,
  type SearchLayout,
  type SearchRankConfig,
  type ThemeMode,
  type TransfersLayout,
} from './rankHelpers';

function readPendingLegacyRank(alreadyMigrated: boolean): SearchRankConfig | null {
  if (alreadyMigrated || typeof localStorage === 'undefined') return null;
  try {
    const raw = localStorage.getItem('solly.ui_prefs');
    if (!raw) return null;
    const legacy = extractLegacySearchRank(JSON.parse(raw));
    return legacy && isCustomSearchRank(legacy) ? legacy : null;
  } catch {
    return null;
  }
}

class UiPreferencesStore {
  private readonly localRaw = new PersistedState<LocalUiPreferences>(
    'solly.ui_prefs',
    createDefaultLocalUiPreferences(),
  );
  private readonly migrated = new PersistedState<boolean>('solly.rank_migrated', false);
  private pendingLegacyMigration: SearchRankConfig | null = readPendingLegacyRank(
    this.migrated.current,
  );
  private migrating = false;
  private bound = false;

  private serverRank = $state<{ spec: string; cutoff: number }>(
    this.pendingLegacyMigration
      ? {
          spec: serializeRankSpec(this.pendingLegacyMigration),
          cutoff: this.pendingLegacyMigration.matchCutoff,
        }
      : canonicalizeServerRank('', 1),
  );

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
    if (this.bound) {
      return;
    }
    this.bound = true;
    sse.on('config.updated', (payload) => {
      if (!this.migrated.current) {
        this.migrated.current = true;
      }
      this.pendingLegacyMigration = null;
      this.applyServerRank(payload.search_rank_spec, payload.search_rank_cutoff);
    });
  }

  /**
   * Reconciles daemon-owned search ranking prefs from GET/PATCH /api/v1/config
   * and performs one-time migration of any pre-v0.4 localStorage custom ranking.
   */
  syncFromDaemon(cfg: { search_rank_spec?: string; search_rank_cutoff?: number }): void {
    const serverSpec = (cfg.search_rank_spec ?? '').trim();
    if (serverSpec !== '') {
      if (!this.migrated.current) {
        this.migrated.current = true;
      }
      this.pendingLegacyMigration = null;
      this.applyServerRank(serverSpec, cfg.search_rank_cutoff);
      return;
    }

    if (!this.migrated.current && this.pendingLegacyMigration !== null) {
      if (this.migrating) {
        return;
      }
      this.migrating = true;
      const legacy = this.pendingLegacyMigration;
      void unwrap(
        patchConfig({
          body: {
            search_rank_spec: serializeRankSpec(legacy),
            search_rank_cutoff: legacy.matchCutoff,
          },
        }),
      )
        .then((updated) => {
          this.migrated.current = true;
          this.pendingLegacyMigration = null;
          this.applyServerRank(updated.search_rank_spec, updated.search_rank_cutoff);
        })
        .catch(() => {})
        .finally(() => {
          this.migrating = false;
        });
      return;
    }

    this.applyServerRank('', cfg.search_rank_cutoff);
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
