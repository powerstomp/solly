import { describe, expect, test } from 'bun:test';
import {
  basenameVirtPath,
  dirnameVirtPath,
  folderLeaf,
  folderParts,
  formatAudioQuality,
  formatBytes,
  formatDuration,
  formatPercent,
  formatSpeed,
} from '../src/lib/utils/format.ts';

describe('format utilities', () => {
  test('formatBytes scales binary units', () => {
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(1024)).toBe('1.00 KiB');
    expect(formatBytes(15 * 1024 * 1024)).toBe('15.0 MiB');
    expect(formatBytes(250 * 1024 * 1024)).toBe('250 MiB');
  });

  test('formatSpeed appends /s', () => {
    expect(formatSpeed(0)).toBe('0 B/s');
    expect(formatSpeed(2048)).toBe('2.00 KiB/s');
  });

  test('formatDuration handles minutes and hours', () => {
    expect(formatDuration(0)).toBe('-');
    expect(formatDuration(65)).toBe('1:05');
    expect(formatDuration(3661)).toBe('1:01:01');
  });

  test('formatAudioQuality distinguishes lossless and lossy', () => {
    expect(formatAudioQuality({ ext: 'flac', sample_rate: 44100, bit_depth: 16 })).toBe(
      'FLAC · 16b/44.1kHz',
    );
    expect(formatAudioQuality({ ext: 'mp3', bitrate: 320, is_vbr: false })).toBe('MP3 · 320 kbps');
    expect(formatAudioQuality({ ext: 'mp3', bitrate: 245, is_vbr: true })).toBe(
      'MP3 · 245 kbps VBR',
    );
  });

  test('formatPercent clamps 0..100', () => {
    expect(formatPercent(0, 0)).toBe(0);
    expect(formatPercent(50, 200)).toBe(25);
    expect(formatPercent(300, 200)).toBe(100);
  });

  test('virt path helpers handle backslash and slash', () => {
    expect(basenameVirtPath('music\\Miles Davis\\01 - So What.flac')).toBe('01 - So What.flac');
    expect(dirnameVirtPath('music\\Miles Davis\\01 - So What.flac')).toBe('music\\Miles Davis');
    expect(basenameVirtPath('music/track.mp3')).toBe('track.mp3');
  });

  test('folderParts and folderLeaf handle roots and nested paths', () => {
    expect(folderParts('')).toEqual({ name: '(root)', parent: '' });
    expect(folderParts('(root)')).toEqual({ name: '(root)', parent: '' });
    expect(folderParts('music\\Miles Davis\\Kind of Blue')).toEqual({
      name: 'Kind of Blue',
      parent: 'music/Miles Davis',
    });
    expect(folderLeaf('music\\Miles Davis\\Kind of Blue')).toBe('Kind of Blue');
    expect(folderLeaf('single')).toBe('single');
  });
});
