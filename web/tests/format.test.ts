import { describe, expect, test } from 'bun:test';
import {
  basenameVirtPath,
  dirnameVirtPath,
  folderLeaf,
  folderParts,
  formatAudioQuality,
  formatBytes,
  formatCountdown,
  formatDateTime,
  formatDayLabel,
  formatDuration,
  formatDurationMs,
  formatIntervalSec,
  formatPercent,
  formatRelativeTime,
  formatSpeed,
  splitFilename,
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

  test('date and relative time helpers include calendar context', () => {
    const now = new Date(2026, 11, 8, 15, 30, 0);
    const sameDay = new Date(2026, 11, 8, 15, 10, 0);
    const yesterday = new Date(2026, 11, 7, 11, 5, 0);
    const lastYear = new Date(2025, 4, 2, 9, 0, 0);

    expect(formatDayLabel(sameDay.getTime(), now)).toBe('Today');
    expect(formatDayLabel(yesterday.getTime(), now)).toBe('Yesterday');
    expect(formatDayLabel(lastYear.getTime(), now)).toContain('2025');
    expect(formatDateTime(sameDay.getTime(), now)).toStartWith('Today, ');
    expect(formatDateTime(yesterday.getTime(), now)).toStartWith('Yesterday, ');
    expect(formatRelativeTime(undefined)).toBe('Never');
    expect(formatRelativeTime(new Date(2026, 11, 8, 15, 29, 40).getTime(), 'Never', now)).toBe(
      'Just now',
    );
    expect(formatRelativeTime(sameDay.getTime(), 'Never', now)).toBe('20m ago');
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

  test('splitFilename preserves short extensions and handles edge cases', () => {
    expect(splitFilename('01 - Track Name.flac')).toEqual({
      stem: '01 - Track Name',
      ext: '.flac',
    });
    expect(splitFilename('無題.log')).toEqual({ stem: '無題', ext: '.log' });
    expect(splitFilename('archive.tar.gz')).toEqual({ stem: 'archive.tar', ext: '.gz' });
    expect(splitFilename('.gitignore')).toEqual({ stem: '.gitignore', ext: '' });
    expect(splitFilename('noext')).toEqual({ stem: 'noext', ext: '' });
    expect(splitFilename('trailing.')).toEqual({ stem: 'trailing.', ext: '' });
    expect(splitFilename('song.verylongextension')).toEqual({
      stem: 'song.verylongextension',
      ext: '',
    });
  });

  test('duration ms, interval, and countdown helpers format human units', () => {
    expect(formatDurationMs(0)).toBe('<1ms');
    expect(formatDurationMs(420)).toBe('420ms');
    expect(formatDurationMs(1460)).toBe('1.5s');
    expect(formatDurationMs(75_000)).toBe('1m 15s');

    expect(formatIntervalSec(0)).toBe('Off');
    expect(formatIntervalSec(45)).toBe('45s');
    expect(formatIntervalSec(720)).toBe('12m');

    const now = new Date(2026, 11, 8, 12, 0, 0);
    expect(formatCountdown(now.getTime() + 95_000, now)).toBe('1m 35s');
    expect(formatCountdown(now.getTime() - 1000, now)).toBe('soon');
  });
});
