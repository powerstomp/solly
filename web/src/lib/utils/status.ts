export type BadgeKind = 'transfer' | 'daemon' | 'peer';

export type BadgeTone = 'ok' | 'accent' | 'warn' | 'danger' | '';

export interface BadgePresentation {
  label: string;
  tone: BadgeTone;
}

const TRANSFER_STATE_META: Record<string, BadgePresentation> = {
  queued: { label: 'Queued', tone: 'warn' },
  transferring: { label: 'Transferring', tone: 'accent' },
  paused: { label: 'Paused', tone: 'warn' },
  completed: { label: 'Completed', tone: 'ok' },
  errored: { label: 'Errored', tone: 'danger' },
};

const DAEMON_STATE_META: Record<string, BadgePresentation> = {
  online: { label: 'Online', tone: 'ok' },
  connecting: { label: 'Connecting', tone: 'warn' },
  handshaking: { label: 'Handshaking', tone: 'warn' },
  reconnecting: { label: 'Reconnecting', tone: 'warn' },
  auth_failed: { label: 'Auth failed', tone: 'danger' },
  disconnected: { label: 'Disconnected', tone: '' },
};

const PEER_STATUS_META: Record<string, BadgePresentation> = {
  online: { label: 'Online', tone: 'ok' },
  away: { label: 'Away', tone: 'warn' },
  offline: { label: 'Offline', tone: '' },
  unknown: { label: 'Unknown', tone: '' },
};

function fallbackLabel(raw: string): string {
  const cleaned = raw.trim().replaceAll('_', ' ');
  if (!cleaned) return 'Unknown';
  return cleaned.charAt(0).toUpperCase() + cleaned.slice(1).toLowerCase();
}

export function presentStatus(kind: BadgeKind, raw: string | undefined | null): BadgePresentation {
  const key = (raw ?? '').trim().toLowerCase();
  const table =
    kind === 'transfer'
      ? TRANSFER_STATE_META
      : kind === 'daemon'
        ? DAEMON_STATE_META
        : PEER_STATUS_META;
  return table[key] ?? { label: fallbackLabel(raw ?? ''), tone: '' };
}

export function badgeClassForTone(tone: BadgeTone): string {
  if (!tone) return '';
  return `badge-${tone}`;
}
