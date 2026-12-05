export type RouteId =
  'search' | 'transfers' | 'browse' | 'chat' | 'shares' | 'peers' | 'wishlists' | 'settings';

export interface RouteLocation {
  id: RouteId;
  params: Record<string, string>;
}

const VALID_ROUTES = new Set<RouteId>([
  'search',
  'transfers',
  'browse',
  'chat',
  'shares',
  'peers',
  'wishlists',
  'settings',
]);

export function parseLocation(pathname: string, search: string): RouteLocation {
  const seg = pathname.replace(/^\/+/, '').split('/')[0] ?? '';
  const id: RouteId = VALID_ROUTES.has(seg as RouteId) ? (seg as RouteId) : 'search';
  const sp = new URLSearchParams(search);
  const params: Record<string, string> = {};
  for (const [k, v] of sp.entries()) {
    if (v !== '') {
      params[k] = v;
    }
  }
  return { id, params };
}

export function buildHref(id: RouteId, params?: Record<string, string>): string {
  const sp = new URLSearchParams();
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      if (v !== '') {
        sp.set(k, v);
      }
    }
  }
  const qs = sp.toString();
  return qs ? `/${id}?${qs}` : `/${id}`;
}
