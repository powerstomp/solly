import { describe, expect, test } from 'bun:test';
import { badgeClassForTone, presentStatus } from '../src/lib/utils/status.ts';

describe('status presentation', () => {
  test('maps transfer, daemon, and peer states to display labels and badge tones', () => {
    expect(presentStatus('transfer', 'completed')).toEqual({ label: 'Completed', tone: 'ok' });
    expect(presentStatus('transfer', 'transferring')).toEqual({
      label: 'Transferring',
      tone: 'accent',
    });
    expect(presentStatus('transfer', 'errored')).toEqual({ label: 'Errored', tone: 'danger' });

    expect(presentStatus('daemon', 'online')).toEqual({ label: 'Online', tone: 'ok' });
    expect(presentStatus('daemon', 'auth_failed')).toEqual({
      label: 'Auth failed',
      tone: 'danger',
    });
    expect(presentStatus('daemon', 'disconnected')).toEqual({ label: 'Disconnected', tone: '' });

    expect(presentStatus('peer', 'away')).toEqual({ label: 'Away', tone: 'warn' });
    expect(badgeClassForTone('ok')).toBe('badge-ok');
    expect(badgeClassForTone('')).toBe('');
  });
});
