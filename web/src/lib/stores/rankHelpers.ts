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
  matchCutoff: number;
  rules: RankRule[];
}

export interface LocalUiPreferences {
  theme: ThemeMode;
  searchLayout: SearchLayout;
  transfersLayout: TransfersLayout;
}

export interface UiPreferences extends LocalUiPreferences {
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
    matchCutoff: 1,
    rules: DEFAULT_RULE_ORDER.map((r) => ({ ...r })),
  };
}

export function createDefaultLocalUiPreferences(): LocalUiPreferences {
  return {
    theme: 'dark',
    searchLayout: 'grouped',
    transfersLayout: 'grouped',
  };
}

export function createDefaultUiPreferences(): UiPreferences {
  return {
    ...createDefaultLocalUiPreferences(),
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
    for (const rawItem of raw.rules) {
      const item = rawItem as Partial<RankRule> | null | undefined;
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

  const enabledCount = rules.filter((r) => r.enabled).length;
  const rawCutoff =
    typeof raw.matchCutoff === 'number' && Number.isFinite(raw.matchCutoff)
      ? Math.round(raw.matchCutoff)
      : fallback.matchCutoff;
  return {
    formats: typeof raw.formats === 'string' ? raw.formats : fallback.formats,
    bitDepth: raw.bitDepth === '24' ? '24' : '16',
    matchCutoff: Math.max(0, Math.min(enabledCount, rawCutoff)),
    rules,
  };
}

export function parseRankSpec(spec: string, matchCutoff = 1): SearchRankConfig {
  const trimmed = spec.trim();
  if (!trimmed) {
    return normalizeRankConfig({ ...createDefaultRankConfig(), matchCutoff });
  }
  const seen = new Set<RankRuleId>();
  const rules: RankRule[] = [];
  let formats = DEFAULT_FORMATS_TEXT;
  let bitDepth: BitDepthPreference = '16';

  for (const rawTok of trimmed.split(',')) {
    const tok = rawTok.trim().toLowerCase();
    if (!tok) continue;
    if (tok.startsWith('format:')) {
      const list = parsePreferredFormats(tok.slice('format:'.length).replaceAll('|', ','));
      if (list.length > 0) {
        formats = list.join(', ');
      }
      if (!seen.has('format')) {
        seen.add('format');
        rules.push({ id: 'format', enabled: true });
      }
    } else if (tok.startsWith('bitdepth:')) {
      const mode = tok.slice('bitdepth:'.length);
      bitDepth = mode.startsWith('24') || mode.includes('hi') ? '24' : '16';
      if (!seen.has('bitdepth')) {
        seen.add('bitdepth');
        rules.push({ id: 'bitdepth', enabled: true });
      }
    } else if (tok === 'log' || tok === 'has_log') {
      if (!seen.has('log')) {
        seen.add('log');
        rules.push({ id: 'log', enabled: true });
      }
    } else if (tok === 'buddy' || tok === 'buddies' || tok === 'is_buddy') {
      if (!seen.has('buddy')) {
        seen.add('buddy');
        rules.push({ id: 'buddy', enabled: true });
      }
    } else if (tok === 'slot' || tok === 'free_slot') {
      if (!seen.has('slot')) {
        seen.add('slot');
        rules.push({ id: 'slot', enabled: true });
      }
    } else if (tok === 'speed') {
      if (!seen.has('speed')) {
        seen.add('speed');
        rules.push({ id: 'speed', enabled: true });
      }
    } else if (tok === 'queue') {
      if (!seen.has('queue')) {
        seen.add('queue');
        rules.push({ id: 'queue', enabled: true });
      }
    }
  }

  for (const def of DEFAULT_RULE_ORDER) {
    if (!seen.has(def.id)) {
      rules.push({ id: def.id, enabled: false });
    }
  }

  return normalizeRankConfig({
    formats,
    bitDepth,
    matchCutoff,
    rules,
  });
}

export function normalizeLocalUiPreferences(
  raw?: Partial<LocalUiPreferences> | null,
): LocalUiPreferences {
  const defaults = createDefaultLocalUiPreferences();
  if (!raw || typeof raw !== 'object') {
    return defaults;
  }
  const theme: ThemeMode =
    raw.theme === 'light' || raw.theme === 'system' || raw.theme === 'dark' ? raw.theme : 'dark';
  return {
    theme,
    searchLayout: raw.searchLayout === 'flat' ? 'flat' : 'grouped',
    transfersLayout: raw.transfersLayout === 'flat' ? 'flat' : 'grouped',
  };
}

export function normalizeUiPreferences(raw?: Partial<UiPreferences> | null): UiPreferences {
  const local = normalizeLocalUiPreferences(raw);
  return {
    ...local,
    searchRank:
      raw && typeof raw === 'object'
        ? normalizeRankConfig(raw.searchRank)
        : createDefaultRankConfig(),
  };
}

/**
 * Resolves raw daemon rank inputs into canonical (spec, clampedCutoff) form.
 */
export function canonicalizeServerRank(
  spec?: string,
  cutoff?: number,
): { spec: string; cutoff: number } {
  const rawCutoff = typeof cutoff === 'number' && Number.isFinite(cutoff) ? cutoff : 1;
  const parsed = parseRankSpec(spec ?? '', rawCutoff);
  return {
    spec: serializeRankSpec(parsed),
    cutoff: parsed.matchCutoff,
  };
}

/**
 * Returns true when a rank config differs from the daemon default.
 */
export function isCustomSearchRank(cfg: SearchRankConfig): boolean {
  const def = canonicalizeServerRank('', 1);
  const norm = normalizeRankConfig(cfg);
  return serializeRankSpec(norm) !== def.spec || norm.matchCutoff !== def.cutoff;
}

/**
 * Extracts legacy v0.3 searchRank stored inside solly.ui_prefs for one-time server migration.
 */
export function extractLegacySearchRank(raw: unknown): SearchRankConfig | null {
  if (!raw || typeof raw !== 'object') return null;
  const candidate = (raw as { searchRank?: unknown }).searchRank;
  if (!candidate || typeof candidate !== 'object') return null;
  return normalizeRankConfig(candidate);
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
