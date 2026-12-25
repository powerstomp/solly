import { SvelteSet } from 'svelte/reactivity';

/**
 * Tracks in-flight async action keys and prevents duplicate concurrent calls for the same key.
 */
export class BusySet {
  private readonly keys = new SvelteSet<string>();

  has(key: string): boolean {
    return this.keys.has(key);
  }

  any(keys: ReadonlyArray<string>): boolean {
    for (const key of keys) {
      if (this.keys.has(key)) return true;
    }
    return false;
  }

  async run<T>(key: string, fn: () => Promise<T>): Promise<T | undefined> {
    if (this.keys.has(key)) return undefined;
    this.keys.add(key);
    try {
      return await fn();
    } finally {
      this.keys.delete(key);
    }
  }

  async runMany<T>(
    keys: ReadonlyArray<string>,
    fn: (todo: string[]) => Promise<T>,
  ): Promise<T | undefined> {
    const todo = keys.filter((k) => !this.keys.has(k));
    if (todo.length === 0) return undefined;
    for (const k of todo) this.keys.add(k);
    try {
      return await fn(todo);
    } finally {
      for (const k of todo) this.keys.delete(k);
    }
  }
}
