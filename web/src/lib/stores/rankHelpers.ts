export type ThemeMode = 'system' | 'dark' | 'light';
export type SearchLayout = 'grouped' | 'flat';
export type TransfersLayout = 'grouped' | 'flat';
export type RankRuleId = 'format' | 'bitdepth' | 'log' | 'buddy' | 'slot' | 'speed' | 'queue';
export type BitDepthPreference = '16' | '24';

export interface RankRule {
  id: RankRuleId;
  enabled: boolean;
}

export interface SearchRankConfig {
  formats: string;
  bitDepth: BitDepthPreference;
  rules: RankRule[];
}

export interface UiPreferences {
  theme: ThemeMode;
  searchLayout: SearchLayout;
  transfersLayout: TransfersLayout;
  searchRank: SearchRankConfig;
}

const DEFAULT_RULE_ORDER: ReadonlyArray<{ id: RankRuleId; enabled: boolean }> = [
  { id: 'format', enabled: true },
  { id: 'bitdepth', enabled: true },
  { id: 'log', enabled: true },
  { id: 'buddy', enabled: true },
  { id: 'slot', enabled: true },
  { id: 'speed', enabled: true },
  { id: 'queue', enabled: false },
];

export const DEFAULT_FORMATS_TEXT = 'flac, lossless';

export function createDefaultRankConfig(): SearchRankConfig {
  return {
    formats: DEFAULT_FORMATS_TEXT,
    bitDepth: '16',
    rules: DEFAULT_RULE_ORDER.map((r) => ({ ...r })),
  };
}

export function createDefaultUiPreferences(): UiPreferences {
  return {
    theme: 'dark',
    searchLayout: 'grouped',
    transfersLayout: 'grouped',
    searchRank: createDefaultRankConfig(),
  };
}

export function resolveTheme(mode: ThemeMode, systemPrefersLight: boolean): 'dark' | 'light' {
  if (mode === 'light') return 'light';
  if (mode === 'dark') return 'dark';
  return systemPrefersLight ? 'light' : 'dark';
}

function isRuleId(value: string): value is RankRuleId {
  return (
    value === 'format' ||
    value === 'bitdepth' ||
    value === 'log' ||
    value === 'buddy' ||
    value === 'slot' ||
    value === 'speed' ||
    value === 'queue'
  );
}

export function normalizeRankConfig(raw?: Partial<SearchRankConfig> | null): SearchRankConfig {
  const fallback = createDefaultRankConfig();
  if (!raw || typeof raw !== 'object') {
    return fallback;
  }

  const seen = new Set<RankRuleId>();
  const rules: RankRule[] = [];
  if (Array.isArray(raw.rules)) {
    for (const item of raw.rules) {
      if (!item || typeof item.id !== 'string' || !isRuleId(item.id) || seen.has(item.id)) {
        continue;
      }
      seen.add(item.id);
      rules.push({ id: item.id, enabled: Boolean(item.enabled) });
    }
  }
  for (const def of DEFAULT_RULE_ORDER) {
    if (!seen.has(def.id)) {
      rules.push({ ...def });
    }
  }

  return {
    formats: typeof raw.formats === 'string' ? raw.formats : fallback.formats,
    bitDepth: raw.bitDepth === '24' ? '24' : '16',
    rules,
  };
}

export function normalizeUiPreferences(raw?: Partial<UiPreferences> | null): UiPreferences {
  const defaults = createDefaultUiPreferences();
  if (!raw || typeof raw !== 'object') {
    return defaults;
  }
  const theme: ThemeMode =
    raw.theme === 'light' || raw.theme === 'system' || raw.theme === 'dark' ? raw.theme : 'dark';
  return {
    theme,
    searchLayout: raw.searchLayout === 'flat' ? 'flat' : 'grouped',
    transfersLayout: raw.transfersLayout === 'flat' ? 'flat' : 'grouped',
    searchRank: normalizeRankConfig(raw.searchRank),
  };
}

export function parsePreferredFormats(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[,|\s;]+/)) {
    const clean = part.trim().toLowerCase().replace(/^\.+/, '');
    if (clean && !seen.has(clean)) {
      seen.add(clean);
      out.push(clean);
    }
  }
  return out;
}

export function serializeRankSpec(cfg: SearchRankConfig): string {
  const tokens: string[] = [];
  const normalized = normalizeRankConfig(cfg);

  for (const rule of normalized.rules) {
    if (!rule.enabled) continue;
    switch (rule.id) {
      case 'format': {
        const list = parsePreferredFormats(normalized.formats);
        if (list.length > 0) {
          tokens.push(`format:${list.join('|')}`);
        }
        break;
      }
      case 'bitdepth':
        tokens.push(`bitdepth:${normalized.bitDepth}`);
        break;
      case 'log':
      case 'buddy':
      case 'slot':
      case 'speed':
      case 'queue':
        tokens.push(rule.id);
        break;
    }
  }

  return tokens.join(',');
}

export function reorderRankRule(
  rules: ReadonlyArray<RankRule>,
  fromIndex: number,
  toIndex: number,
): RankRule[] {
  if (
    fromIndex === toIndex ||
    fromIndex < 0 ||
    fromIndex >= rules.length ||
    toIndex < 0 ||
    toIndex >= rules.length
  ) {
    return rules.map((r) => ({ ...r }));
  }
  const copy = rules.map((r) => ({ ...r }));
  const [moved] = copy.splice(fromIndex, 1);
  if (moved) {
    copy.splice(toIndex, 0, moved);
  }
  return copy;
}

export function moveRankRule(
  rules: ReadonlyArray<RankRule>,
  index: number,
  delta: -1 | 1,
): RankRule[] {
  return reorderRankRule(rules, index, index + delta);
}
