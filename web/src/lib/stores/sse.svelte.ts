import { FiniteStateMachine } from 'runed';
import {
  SSE_EVENT_TYPES,
  buildSseUrl,
  parseSsePayload,
  type SseEventMap,
  type SseListener,
} from '../api/sse';
import { auth } from './auth.svelte';

export type SseConnectionState = 'disconnected' | 'connecting' | 'connected' | 'reconnecting';
type SseEvent = 'start' | 'open' | 'error' | 'retry' | 'stop';

class SseStore {
  readonly fsm = new FiniteStateMachine<SseConnectionState, SseEvent>('disconnected', {
    disconnected: {
      start: 'connecting',
    },
    connecting: {
      open: 'connected',
      error: 'reconnecting',
      stop: 'disconnected',
    },
    connected: {
      error: 'reconnecting',
      stop: 'disconnected',
      start: 'connecting',
    },
    reconnecting: {
      retry: 'reconnecting',
      start: 'connecting',
      open: 'connected',
      stop: 'disconnected',
    },
  });

  lastError = $state<string>('');
  private source: EventSource | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private attempt = 0;
  private active = false;
  private listeners = new Map<keyof SseEventMap, Set<SseListener<never>>>();

  get state(): SseConnectionState {
    return this.fsm.current;
  }

  on<K extends keyof SseEventMap>(type: K, listener: SseListener<K>): () => void {
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    const typed = listener as SseListener<never>;
    set.add(typed);
    return () => {
      set.delete(typed);
    };
  }

  start(): void {
    if (this.active) {
      return;
    }
    this.active = true;
    this.connect();
  }

  restart(): void {
    this.disconnectSource();
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.attempt = 0;
    this.active = true;
    this.connect();
  }

  stop(): void {
    this.active = false;
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.disconnectSource();
    this.lastError = '';
    this.fsm.send('stop');
  }

  private disconnectSource(): void {
    if (this.source) {
      this.source.close();
      this.source = null;
    }
  }

  private connect(): void {
    if (!this.active || typeof EventSource === 'undefined') {
      return;
    }
    this.disconnectSource();
    if (this.attempt > 0) {
      this.fsm.send('retry');
    } else {
      this.fsm.send('start');
    }
    this.lastError = '';

    const es = new EventSource(buildSseUrl(auth.token));
    this.source = es;

    es.onopen = () => {
      this.attempt = 0;
      this.lastError = '';
      this.fsm.send('open');
    };

    for (const evType of SSE_EVENT_TYPES) {
      es.addEventListener(evType, (event) => {
        if (!(event instanceof MessageEvent) || typeof event.data !== 'string') {
          return;
        }
        const parsed = parseSsePayload(evType, event.data);
        if (parsed == null) {
          return;
        }
        this.emit(evType, parsed);
      });
    }

    es.onerror = () => {
      this.disconnectSource();
      if (!this.active) {
        return;
      }
      this.lastError = 'SSE connection lost';
      this.fsm.send('error');
      const delay = Math.min(15000, 1000 * 2 ** Math.min(this.attempt, 4));
      this.attempt++;
      this.reconnectTimer = setTimeout(() => {
        this.reconnectTimer = null;
        this.connect();
      }, delay);
    };
  }

  private emit<K extends keyof SseEventMap>(type: K, payload: SseEventMap[K]): void {
    const set = this.listeners.get(type);
    if (!set) {
      return;
    }
    for (const fn of set) {
      (fn as SseListener<K>)(payload);
    }
  }
}

export const sse = new SseStore();
