import { describe, expect, test } from 'bun:test';
import {
  buildSearchFolderNodes,
  relativeSubfolderPath,
  suggestedNestedDestSubdir,
} from '../src/lib/stores/searchFolderTree.ts';
import type { SearchFolderGroupDto } from '../src/lib/api/generated/types.gen.ts';

function fg(dir: string): SearchFolderGroupDto {
  return {
    bit_depth: 16,
    bitrate: 0,
    dir,
    ext: 'flac',
    file_count: 1,
    files: [],
    has_log: false,
    has_mixed_formats: false,
    is_preferred: false,
    is_private: false,
    is_vbr: false,
    sample_rate: 44100,
    total_size: 100,
  };
}

describe('searchFolderTree', () => {
  test('relativeSubfolderPath handles mixed separators and case differences', () => {
    expect(relativeSubfolderPath('Music\\Artist - Album', 'music\\artist - album\\Extras')).toBe(
      'Extras',
    );
    expect(relativeSubfolderPath('Music/Album/', 'Music/Album/Disc 2/Bonus')).toBe('Disc 2/Bonus');
    expect(relativeSubfolderPath('Music/Album', 'Music/Album Deluxe')).toBe('');
    expect(relativeSubfolderPath('Music/Album', 'Music/Album')).toBe('');
  });

  test('buildSearchFolderNodes nests arbitrary child subfolders beneath nearest ancestor', () => {
    const nodes = buildSearchFolderNodes([
      fg('Music\\Artist - Album\\Artwork'),
      fg('Music\\Other'),
      fg('Music\\Artist - Album'),
      fg('Music\\Artist - Album\\Disc 2'),
      fg('Music\\Artist - Album\\Disc 2\\Bonus'),
    ]);

    expect(nodes.map((n) => [n.folder.dir, n.depth, n.relativePath])).toEqual([
      ['Music\\Other', 0, ''],
      ['Music\\Artist - Album', 0, ''],
      ['Music\\Artist - Album\\Artwork', 1, 'Artwork'],
      ['Music\\Artist - Album\\Disc 2', 1, 'Disc 2'],
      ['Music\\Artist - Album\\Disc 2\\Bonus', 2, 'Bonus'],
    ]);

    const albumNode = nodes[1]!;
    expect(albumNode.descendants.map((d) => d.dir)).toEqual([
      'Music\\Artist - Album\\Artwork',
      'Music\\Artist - Album\\Disc 2',
      'Music\\Artist - Album\\Disc 2\\Bonus',
    ]);

    const bonusNode = nodes[4]!;
    expect(bonusNode.parentDir).toBe('Music\\Artist - Album\\Disc 2');
    expect(bonusNode.rootParentDir).toBe('Music\\Artist - Album');
    expect(suggestedNestedDestSubdir(bonusNode.rootParentDir, bonusNode.folder.dir)).toBe(
      'Artist - Album/Disc 2/Bonus',
    );
  });

  test('keeps sibling folders flat when shared parent is not in results', () => {
    const nodes = buildSearchFolderNodes([fg('Music/Album/CD1'), fg('Music/Album/CD2')]);
    expect(nodes.every((n) => n.depth === 0 && n.descendants.length === 0)).toBe(true);
  });
});
