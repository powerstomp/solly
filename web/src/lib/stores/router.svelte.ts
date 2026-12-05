import { buildHref, parseLocation, type RouteId, type RouteLocation } from './routerHelpers';

export type { RouteId, RouteLocation };
export { buildHref, parseLocation };

class RouterStore {
  current = $state<RouteLocation>(
    typeof window !== 'undefined'
      ? parseLocation(window.location.pathname, window.location.search)
      : { id: 'search', params: {} },
  );

  constructor() {
    if (typeof window !== 'undefined') {
      window.addEventListener('popstate', () => {
        this.current = parseLocation(window.location.pathname, window.location.search);
      });
    }
  }

  navigate(id: RouteId, params?: Record<string, string>, replace = false): void {
    const href = buildHref(id, params);
    const next: RouteLocation = { id, params: params ? { ...params } : {} };
    this.current = next;
    if (typeof window !== 'undefined') {
      if (replace) {
        window.history.replaceState(null, '', href);
      } else {
        window.history.pushState(null, '', href);
      }
    }
  }
}

export const router = new RouterStore();
