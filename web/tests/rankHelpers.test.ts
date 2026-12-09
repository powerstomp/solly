import { describe, expect, test } from 'bun:test';
import {
  canonicalizeServerRank,
  createDefaultRankConfig,
  extractLegacySearchRank,
  isCustomSearchRank,
  moveRankRule,
  normalizeRankConfig,
  normalizeUiPreferences,
  parsePreferredFormats,
  parseRankSpec,
  reorderRankRule,
  resolveTheme,
  serializeRankSpec,
} from '../src/lib/stores/rankHelpers';

describe('rankHelpers', () => {
  test('parses formats cleanly without hardcoding codecs', () => {
    expect(parsePreferredFormats('.opus, FLAC lossless;opus')).toEqual([
      'opus',
      'flac',
      'lossless',
    ]);
  });

  test('serializes default rank spec in order', () => {
    const cfg = createDefaultRankConfig();
    expect(serializeRankSpec(cfg)).toBe('format:flac|lossless,bitdepth:16,log,buddy,slot,speed');
  });

  test('serializes custom order and bit depth', () => {
    const cfg = createDefaultRankConfig();
    cfg.formats = 'opus, flac';
    cfg.bitDepth = '24';
    // Move 'log' (index 2) up above 'bitdepth' (index 1)
    cfg.rules = moveRankRule(cfg.rules, 2, -1);
    expect(serializeRankSpec(cfg)).toBe('format:opus|flac,log,bitdepth:24,buddy,slot,speed');

    // Drag 'speed' (index 5) to top (index 0)
    cfg.rules = reorderRankRule(cfg.rules, 5, 0);
    expect(serializeRankSpec(cfg)).toBe('speed,format:opus|flac,log,bitdepth:24,buddy,slot');
  });

  test('normalizes incomplete persisted preferences safely', () => {
    const prefs = normalizeUiPreferences({
      searchLayout: 'flat',
      searchRank: normalizeRankConfig({
        rules: [{ id: 'log', enabled: true }],
      }),
    });
    expect(prefs.theme).toBe('dark');
    expect(prefs.searchLayout).toBe('flat');
    expect(prefs.transfersLayout).toBe('grouped');
    expect(prefs.searchRank.rules.map((r) => r.id)).toEqual([
      'log',
      'format',
      'bitdepth',
      'buddy',
      'slot',
      'speed',
      'queue',
    ]);
  });

  test('resolves explicit and system theme modes', () => {
    expect(resolveTheme('dark', true)).toBe('dark');
    expect(resolveTheme('light', false)).toBe('light');
    expect(resolveTheme('system', true)).toBe('light');
    expect(resolveTheme('system', false)).toBe('dark');
    expect(normalizeUiPreferences({ theme: 'light' }).theme).toBe('light');
  });

  test('parseRankSpec round-trips spec and clamps matchCutoff', () => {
    const parsed = parseRankSpec('format:opus|flac,log,bitdepth:24,slot', 2);
    expect(parsed.formats).toBe('opus, flac');
    expect(parsed.bitDepth).toBe('24');
    expect(parsed.matchCutoff).toBe(2);
    expect(parsed.rules.filter((r) => r.enabled).map((r) => r.id)).toEqual([
      'format',
      'log',
      'bitdepth',
      'slot',
    ]);
    expect(serializeRankSpec(parsed)).toBe('format:opus|flac,log,bitdepth:24,slot');

    const clamped = parseRankSpec('format:flac,slot', 99);
    expect(clamped.matchCutoff).toBe(2);
  });

  test('canonicalizes daemon rank and detects legacy custom configs cleanly', () => {
    const def = canonicalizeServerRank('', 1);
    expect(def).toEqual({
      spec: 'format:flac|lossless,bitdepth:16,log,buddy,slot,speed',
      cutoff: 1,
    });
    expect(canonicalizeServerRank('format:flac,slot', 99)).toEqual({
      spec: 'format:flac,slot',
      cutoff: 2,
    });

    const base = createDefaultRankConfig();
    expect(isCustomSearchRank(base)).toBe(false);
    expect(isCustomSearchRank({ ...base, formats: 'opus' })).toBe(true);
    expect(isCustomSearchRank({ ...base, matchCutoff: 2 })).toBe(true);

    expect(extractLegacySearchRank(null)).toBeNull();
    expect(extractLegacySearchRank({ theme: 'dark' })).toBeNull();
    const extracted = extractLegacySearchRank({
      theme: 'light',
      searchRank: { formats: 'opus, flac', matchCutoff: 3 },
    });
    expect(extracted?.formats).toBe('opus, flac');
    expect(extracted?.matchCutoff).toBe(3);
  });
});
