import { describe, expect, test } from 'bun:test';
import {
  ancestorChain,
  breadcrumbsForPath,
  buildVisibleTreeRows,
  DEFAULT_FOLDER_CHILD_LIMIT,
  folderLeafName,
  limitIncludingChild,
  treeRowKey,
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
    const children = new Map<string, string[]>([
      ['', ['Books', 'Music']],
      ['Music', ['Music\\Album1', 'Music\\Album2']],
      ['Music\\Album1', []],
    ]);
    const rows = buildVisibleTreeRows(children, new Set(['Music']), new Set(['Music\\Album2']));
    expect(rows).toEqual([
      {
        kind: 'folder',
        path: 'Books',
        name: 'Books',
        depth: 0,
        expanded: false,
        loading: false,
        hasChildren: null,
      },
      {
        kind: 'folder',
        path: 'Music',
        name: 'Music',
        depth: 0,
        expanded: true,
        loading: false,
        hasChildren: true,
      },
      {
        kind: 'folder',
        path: 'Music\\Album1',
        name: 'Album1',
        depth: 1,
        expanded: false,
        loading: false,
        hasChildren: false,
      },
      {
        kind: 'folder',
        path: 'Music\\Album2',
        name: 'Album2',
        depth: 1,
        expanded: false,
        loading: true,
        hasChildren: null,
      },
    ]);
  });

  test('buildVisibleTreeRows caps large folders per parent with a more row', () => {
    const many = Array.from({ length: 450 }, (_, i) => `Music\\Dir${i}`);
    const children = new Map<string, string[]>([
      ['', ['Music', 'Videos']],
      ['Music', many],
    ]);
    const rows = buildVisibleTreeRows(children, new Set(['Music']), new Set());
    expect(rows).toHaveLength(2 + DEFAULT_FOLDER_CHILD_LIMIT + 1);
    const moreRow = rows[1 + DEFAULT_FOLDER_CHILD_LIMIT];
    expect(moreRow).toEqual({
      kind: 'more',
      parentPath: 'Music',
      depth: 1,
      shown: DEFAULT_FOLDER_CHILD_LIMIT,
      total: 450,
      remaining: 250,
    });
    expect(moreRow ? treeRowKey(moreRow) : '').toBe('\0more\0Music');
    expect(rows[rows.length - 1]).toMatchObject({ kind: 'folder', path: 'Videos', depth: 0 });

    const expandedRows = buildVisibleTreeRows(
      children,
      new Set(['Music']),
      new Set(),
      '',
      new Map([['Music', 500]]),
    );
    expect(expandedRows).toHaveLength(452);
    expect(expandedRows.some((r) => r.kind === 'more')).toBe(false);
  });

  test('limitIncludingChild bumps limit to reveal deep-linked child', () => {
    const children = Array.from({ length: 500 }, (_, i) => `Music\\Dir${i}`);
    expect(limitIncludingChild(children, 'Music\\Dir10')).toBe(DEFAULT_FOLDER_CHILD_LIMIT);
    expect(limitIncludingChild(children, 'Music\\Dir425')).toBe(600);
    expect(limitIncludingChild(children, 'Music\\Missing')).toBe(DEFAULT_FOLDER_CHILD_LIMIT);
  });

  test('buildVisibleTreeRows filters loaded tree while keeping matching ancestors', () => {
    const children = new Map<string, string[]>([
      ['', ['Books', 'Music']],
      ['Books', ['Books\\SciFi']],
      ['Music', ['Music\\Deftones', 'Music\\Opeth']],
    ]);
    const rows = buildVisibleTreeRows(children, new Set(), new Set(), 'deftones');
    expect(
      rows.map((r) =>
        r.kind === 'folder' ? { path: r.path, depth: r.depth, expanded: r.expanded } : null,
      ),
    ).toEqual([
      { path: 'Music', depth: 0, expanded: true },
      { path: 'Music\\Deftones', depth: 1, expanded: false },
    ]);
  });

  test('buildVisibleTreeRows handles deep multi-level filtering in linear time', () => {
    const children = new Map<string, string[]>([['', ['Root']]]);
    let cur = 'Root';
    for (let i = 0; i < 60; i++) {
      const next = `${cur}\\Dir${i}`;
      children.set(cur, [next]);
      cur = next;
    }
    const target = `${cur}\\Deftones`;
    children.set(cur, [target]);
    const rows = buildVisibleTreeRows(children, new Set(), new Set(), 'deftones');
    expect(rows).toHaveLength(62);
    expect(rows[0]).toMatchObject({ kind: 'folder', expanded: true });
    expect(rows[61]).toMatchObject({ kind: 'folder', path: target, expanded: false });
  });
});
