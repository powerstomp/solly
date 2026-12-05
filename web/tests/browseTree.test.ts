import { describe, expect, test } from 'bun:test';
import {
  ancestorChain,
  breadcrumbsForPath,
  buildVisibleTreeRows,
  folderLeafName,
} from '../src/lib/stores/browseTree';

describe('browse tree helpers', () => {
  test('ancestorChain produces root and intermediate parents for deep paths', () => {
    expect(ancestorChain('')).toEqual([]);
    expect(ancestorChain('Music')).toEqual(['']);
    expect(ancestorChain('Music\\Artist\\Album')).toEqual(['', 'Music', 'Music\\Artist']);
    expect(ancestorChain('audio/flacs/2025')).toEqual(['', 'audio', 'audio/flacs']);
  });

  test('breadcrumbsForPath and folderLeafName preserve separators', () => {
    expect(folderLeafName('')).toBe('(root)');
    expect(folderLeafName('Music\\Artist\\Album')).toBe('Album');
    expect(breadcrumbsForPath('Music\\Artist\\Album')).toEqual([
      { label: 'Music', path: 'Music' },
      { label: 'Artist', path: 'Music\\Artist' },
      { label: 'Album', path: 'Music\\Artist\\Album' },
    ]);
  });

  test('buildVisibleTreeRows respects expanded state and child counts', () => {
    const children = {
      '': ['Books', 'Music'],
      Music: ['Music\\Album1', 'Music\\Album2'],
      'Music\\Album1': [],
    };
    const rows = buildVisibleTreeRows(children, { Music: true }, { 'Music\\Album2': true });
    expect(rows).toEqual([
      {
        path: 'Books',
        name: 'Books',
        depth: 0,
        expanded: false,
        loading: false,
        hasChildren: null,
      },
      {
        path: 'Music',
        name: 'Music',
        depth: 0,
        expanded: true,
        loading: false,
        hasChildren: true,
      },
      {
        path: 'Music\\Album1',
        name: 'Album1',
        depth: 1,
        expanded: false,
        loading: false,
        hasChildren: false,
      },
      {
        path: 'Music\\Album2',
        name: 'Album2',
        depth: 1,
        expanded: false,
        loading: true,
        hasChildren: null,
      },
    ]);
  });

  test('buildVisibleTreeRows filters loaded tree while keeping matching ancestors', () => {
    const children = {
      '': ['Books', 'Music'],
      Books: ['Books\\SciFi'],
      Music: ['Music\\Deftones', 'Music\\Opeth'],
    };
    const rows = buildVisibleTreeRows(children, {}, {}, 'deftones');
    expect(rows.map((r) => ({ path: r.path, depth: r.depth, expanded: r.expanded }))).toEqual([
      { path: 'Music', depth: 0, expanded: true },
      { path: 'Music\\Deftones', depth: 1, expanded: false },
    ]);
  });

  test('buildVisibleTreeRows handles deep multi-level filtering in linear time', () => {
    const children: Record<string, string[]> = { '': ['Root'] };
    let cur = 'Root';
    for (let i = 0; i < 60; i++) {
      const next = `${cur}\\Dir${i}`;
      children[cur] = [next];
      cur = next;
    }
    const target = `${cur}\\Deftones`;
    children[cur] = [target];
    const rows = buildVisibleTreeRows(children, {}, {}, 'deftones');
    expect(rows).toHaveLength(62);
    expect(rows[0]?.expanded).toBe(true);
    expect(rows[61]?.path).toBe(target);
    expect(rows[61]?.expanded).toBe(false);
  });
});
