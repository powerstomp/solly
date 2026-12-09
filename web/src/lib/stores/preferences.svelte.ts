import { PersistedState } from 'runed';
import { unwrap } from '../api/client';
import { patchConfig } from '../api/generated/sdk.gen';
import {
  createDefaultRankConfig,
  createDefaultUiPreferences,
  moveRankRule,
  normalizeUiPreferences,
  parseRankSpec,
  reorderRankRule,
  serializeRankSpec,
  type BitDepthPreference,
  type RankRuleId,
  type SearchLayout,
  type SearchRankConfig,
  type ThemeMode,
  type TransfersLayout,
  type UiPreferences,
} from './rankHelpers';

class UiPreferencesStore {
  private readonly raw = new PersistedState<UiPreferences>(
    'solly.ui_prefs',
    createDefaultUiPreferences(),
  );
  private readonly migrated = new PersistedState<boolean>('solly.rank_migrated', false);
  private syncTimer: ReturnType<typeof setTimeout> | null = null;
  private syncingFromServer = false;

  readonly value = $derived(normalizeUiPreferences(this.raw.current));
  readonly theme = $derived<ThemeMode>(this.value.theme);
  readonly searchLayout = $derived<SearchLayout>(this.value.searchLayout);
  readonly transfersLayout = $derived<TransfersLayout>(this.value.transfersLayout);
  readonly searchRank = $derived<SearchRankConfig>(this.value.searchRank);
  readonly rankSpec = $derived(serializeRankSpec(this.value.searchRank));
  readonly rankCutoff = $derived(this.value.searchRank.matchCutoff);

  private update(patch: Partial<UiPreferences>): void {
    this.raw.current = normalizeUiPreferences({
      ...this.value,
      ...patch,
    });
  }

  private scheduleRankSync(): void {
    if (this.syncingFromServer || typeof window === 'undefined') return;
    if (this.syncTimer !== null) {
      clearTimeout(this.syncTimer);
    }
    const spec = serializeRankSpec(this.value.searchRank);
    const cutoff = this.value.searchRank.matchCutoff;
    this.syncTimer = setTimeout(() => {
      this.syncTimer = null;
      void unwrap(
        patchConfig({
          body: {
            search_rank_spec: spec,
            search_rank_cutoff: cutoff,
          },
        }),
      )
        .then(() => {
          this.migrated.current = true;
        })
        .catch(() => {});
    }, 300);
  }

  private updateRank(patch: Partial<SearchRankConfig>): void {
    this.update({
      searchRank: {
        ...this.value.searchRank,
        ...patch,
      },
    });
    this.scheduleRankSync();
  }

  syncFromDaemon(cfg: { search_rank_spec?: string; search_rank_cutoff?: number }): void {
    const serverSpec = (cfg.search_rank_spec ?? '').trim();
    const serverCutoff = typeof cfg.search_rank_cutoff === 'number' ? cfg.search_rank_cutoff : 1;
    if (serverSpec !== '') {
      this.syncingFromServer = true;
      try {
        this.update({
          searchRank: parseRankSpec(serverSpec, serverCutoff),
        });
        this.migrated.current = true;
      } finally {
        this.syncingFromServer = false;
      }
      return;
    }

    const defaultCfg = createDefaultRankConfig();
    const localSpec = serializeRankSpec(this.value.searchRank);
    const isLocalCustom =
      localSpec !== serializeRankSpec(defaultCfg) ||
      this.value.searchRank.matchCutoff !== defaultCfg.matchCutoff;

    if (!this.migrated.current && isLocalCustom) {
      this.migrated.current = true;
      void unwrap(
        patchConfig({
          body: {
            search_rank_spec: localSpec,
            search_rank_cutoff: this.value.searchRank.matchCutoff,
          },
        }),
      ).catch(() => {});
      return;
    }

    this.syncingFromServer = true;
    try {
      this.update({
        searchRank: {
          ...this.value.searchRank,
          matchCutoff: serverCutoff,
        },
      });
    } finally {
      this.syncingFromServer = false;
    }
  }

  setTheme(theme: ThemeMode): void {
    this.update({ theme });
  }

  setSearchLayout(layout: SearchLayout): void {
    this.update({ searchLayout: layout });
  }

  setTransfersLayout(layout: TransfersLayout): void {
    this.update({ transfersLayout: layout });
  }

  setFormats(formats: string): void {
    this.updateRank({ formats });
  }

  setBitDepth(bitDepth: BitDepthPreference): void {
    this.updateRank({ bitDepth });
  }

  setMatchCutoff(matchCutoff: number): void {
    this.updateRank({ matchCutoff });
  }

  toggleRule(id: RankRuleId): void {
    this.updateRank({
      rules: this.value.searchRank.rules.map((r) =>
        r.id === id ? { ...r, enabled: !r.enabled } : r,
      ),
    });
  }

  moveRule(index: number, delta: -1 | 1): void {
    this.updateRank({
      rules: moveRankRule(this.value.searchRank.rules, index, delta),
    });
  }

  reorderRule(fromIndex: number, toIndex: number): void {
    this.updateRank({
      rules: reorderRankRule(this.value.searchRank.rules, fromIndex, toIndex),
    });
  }

  resetRankDefaults(): void {
    this.update({ searchRank: createDefaultRankConfig() });
    this.scheduleRankSync();
  }

  setSearchRank(searchRank: SearchRankConfig): void {
    this.update({ searchRank });
    this.scheduleRankSync();
  }
}

export const uiPrefs = new UiPreferencesStore();
