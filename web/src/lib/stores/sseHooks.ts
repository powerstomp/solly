import { onMount } from 'svelte';
import type { SseEventMap, SseListener } from '../api/sse';
import { sse } from './sse.svelte';

/** Subscribes to a typed SSE event for the lifetime of the mounted component. */
export function useSseEvent<K extends keyof SseEventMap>(type: K, listener: SseListener<K>): void {
  onMount(() => sse.on(type, listener));
}
