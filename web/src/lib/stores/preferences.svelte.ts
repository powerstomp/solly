import { PersistedState } from 'runed';
import {
  createDefaultRankConfig,
  createDefaultUiPreferences,
  moveRankRule,
  normalizeUiPreferences,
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

  readonly value = $derived(normalizeUiPreferences(this.raw.current));
  readonly theme = $derived<ThemeMode>(this.value.theme);
  readonly searchLayout = $derived<SearchLayout>(this.value.searchLayout);
  readonly transfersLayout = $derived<TransfersLayout>(this.value.transfersLayout);
  readonly searchRank = $derived<SearchRankConfig>(this.value.searchRank);
  readonly rankSpec = $derived(serializeRankSpec(this.value.searchRank));

  private update(patch: Partial<UiPreferences>): void {
    this.raw.current = normalizeUiPreferences({
      ...this.value,
      ...patch,
    });
  }

  private updateRank(patch: Partial<SearchRankConfig>): void {
    this.update({
      searchRank: {
        ...this.value.searchRank,
        ...patch,
      },
    });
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
  }

  setSearchRank(searchRank: SearchRankConfig): void {
    this.update({ searchRank });
  }
}

export const uiPrefs = new UiPreferencesStore();
