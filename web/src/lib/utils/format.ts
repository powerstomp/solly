const BYTE_UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB'] as const;

export function formatBytes(bytes: number | undefined | null): string {
  if (bytes == null || !Number.isFinite(bytes) || bytes <= 0) {
    return '0 B';
  }
  let idx = 0;
  let value = bytes;
  while (value >= 1024 && idx < BYTE_UNITS.length - 1) {
    value /= 1024;
    idx++;
  }
  const decimals = idx === 0 ? 0 : value >= 100 ? 0 : value >= 10 ? 1 : 2;
  return `${value.toFixed(decimals)} ${BYTE_UNITS[idx] ?? 'B'}`;
}

export function formatSpeed(bps: number | undefined | null): string {
  if (bps == null || !Number.isFinite(bps) || bps <= 0) {
    return '0 B/s';
  }
  return `${formatBytes(bps)}/s`;
}

export function formatDuration(seconds: number | undefined | null): string {
  if (seconds == null || !Number.isFinite(seconds) || seconds <= 0) {
    return '-';
  }
  const s = Math.floor(seconds);
  const hrs = Math.floor(s / 3600);
  const mins = Math.floor((s % 3600) / 60);
  const secs = s % 60;
  if (hrs > 0) {
    return `${hrs}:${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
  }
  return `${mins}:${String(secs).padStart(2, '0')}`;
}

export function formatAudioQuality(hit: {
  ext?: string | undefined;
  bitrate?: number | undefined;
  sample_rate?: number | undefined;
  bit_depth?: number | undefined;
  is_vbr?: boolean | undefined;
}): string {
  const parts: string[] = [];
  if (hit.ext) {
    parts.push(hit.ext.toUpperCase());
  }
  if (hit.sample_rate && hit.bit_depth) {
    const khz = (hit.sample_rate / 1000).toFixed(hit.sample_rate % 1000 === 0 ? 0 : 1);
    parts.push(`${hit.bit_depth}b/${khz}kHz`);
  } else if (hit.bitrate) {
    parts.push(`${hit.bitrate} kbps${hit.is_vbr ? ' VBR' : ''}`);
  }
  return parts.join(' · ') || '-';
}

export function formatPercent(done: number, total: number): number {
  if (!total || total <= 0) {
    return 0;
  }
  return Math.min(100, Math.max(0, (done / total) * 100));
}

export function parseTimestamp(ts: string | number | undefined | null): Date | null {
  if (ts == null || ts === '') {
    return null;
  }
  const date = typeof ts === 'number' ? new Date(ts > 1e12 ? ts : ts * 1000) : new Date(ts);
  return Number.isNaN(date.getTime()) ? null : date;
}

export function isSameLocalDay(a: Date, b: Date): boolean {
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  );
}

export function formatTimeShort(ts: string | number | undefined | null): string {
  const date = parseTimestamp(ts);
  if (!date) return '-';
  return date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

export function formatDayLabel(
  ts: string | number | undefined | null,
  now: Date = new Date(),
): string {
  const date = parseTimestamp(ts);
  if (!date) return '-';
  if (isSameLocalDay(date, now)) return 'Today';
  const yesterday = new Date(now);
  yesterday.setDate(now.getDate() - 1);
  if (isSameLocalDay(date, yesterday)) return 'Yesterday';
  return date.toLocaleDateString([], {
    month: 'short',
    day: 'numeric',
    ...(date.getFullYear() !== now.getFullYear() ? { year: 'numeric' } : {}),
  });
}

export function formatDateTime(
  ts: string | number | undefined | null,
  now: Date = new Date(),
): string {
  const date = parseTimestamp(ts);
  if (!date) return '-';
  const time = formatTimeShort(date.getTime());
  return `${formatDayLabel(date.getTime(), now)}, ${time}`;
}

export function formatRelativeTime(
  ts: string | number | undefined | null,
  fallback = 'Never',
  now: Date = new Date(),
): string {
  const date = parseTimestamp(ts);
  if (!date) return fallback;
  const diffSec = Math.floor((now.getTime() - date.getTime()) / 1000);
  if (diffSec >= 0 && diffSec < 60) return 'Just now';
  if (diffSec >= 60 && diffSec < 3600) return `${Math.floor(diffSec / 60)}m ago`;
  if (diffSec >= 3600 && diffSec < 86400 && isSameLocalDay(date, now)) {
    return `${Math.floor(diffSec / 3600)}h ago`;
  }
  return formatDateTime(date.getTime(), now);
}

export function formatFullDateTime(ts: string | number | undefined | null): string {
  const date = parseTimestamp(ts);
  if (!date) return '';
  return date.toLocaleString();
}

export function formatTimestamp(ts: string | number | undefined | null): string {
  return formatDateTime(ts);
}

export function formatDurationMs(ms: number | undefined | null): string {
  if (ms == null || !Number.isFinite(ms) || ms <= 0) return '<1ms';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const secs = ms / 1000;
  if (secs < 60) return `${secs.toFixed(secs >= 10 ? 0 : 1)}s`;
  const mins = Math.floor(secs / 60);
  const rem = Math.round(secs % 60);
  return rem > 0 ? `${mins}m ${rem}s` : `${mins}m`;
}

export function formatIntervalSec(sec: number | undefined | null): string {
  if (sec == null || !Number.isFinite(sec) || sec <= 0) return 'Off';
  if (sec < 60) return `${Math.round(sec)}s`;
  const mins = Math.floor(sec / 60);
  const rem = Math.round(sec % 60);
  return rem > 0 ? `${mins}m ${rem}s` : `${mins}m`;
}

export function formatCountdown(
  ts: string | number | undefined | null,
  now: Date = new Date(),
): string {
  const date = parseTimestamp(ts);
  if (!date) return '';
  const diffSec = Math.max(0, Math.ceil((date.getTime() - now.getTime()) / 1000));
  if (diffSec === 0) return 'soon';
  return formatIntervalSec(diffSec);
}

export function basenameVirtPath(virtPath: string): string {
  const normalized = virtPath.replaceAll('\\', '/');
  const idx = normalized.lastIndexOf('/');
  return idx >= 0 ? normalized.slice(idx + 1) : normalized;
}

export function dirnameVirtPath(virtPath: string): string {
  const sep = virtPath.includes('\\') ? '\\' : '/';
  const idx = virtPath.lastIndexOf(sep);
  return idx >= 0 ? virtPath.slice(0, idx) : '';
}

export function folderParts(dir: string): { name: string; parent: string } {
  if (!dir || dir === '(root)') return { name: '(root)', parent: '' };
  const parts = dir.split(/[\\/]/).filter(Boolean);
  if (parts.length === 0) return { name: dir, parent: '' };
  return {
    name: parts[parts.length - 1]!,
    parent: parts.slice(0, -1).join('/'),
  };
}

export function folderLeaf(dir: string): string {
  const parts = dir.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] ?? dir;
}

export function splitFilename(name: string): { stem: string; ext: string } {
  const dot = name.lastIndexOf('.');
  if (dot <= 0 || dot >= name.length - 1 || name.length - dot > 10) {
    return { stem: name, ext: '' };
  }
  return { stem: name.slice(0, dot), ext: name.slice(dot) };
}
