export interface BrowseTreeRow {
  path: string;
  name: string;
  depth: number;
  expanded: boolean;
  loading: boolean;
  /** null = children not fetched yet; true/false once known */
  hasChildren: boolean | null;
}

export function folderLeafName(path: string): string {
  if (!path) return '(root)';
  const parts = path.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] ?? path;
}

/** Returns parent folder paths from root ('') down to the immediate parent of path. */
export function ancestorChain(path: string): string[] {
  if (!path) return [];
  const sep = path.includes('\\') ? '\\' : '/';
  const parts = path.split(sep).filter(Boolean);
  if (parts.length <= 1) {
    return [''];
  }
  const parents = [''];
  for (let i = 1; i < parts.length; i++) {
    parents.push(parts.slice(0, i).join(sep));
  }
  return parents;
}

export function breadcrumbsForPath(path: string): Array<{ label: string; path: string }> {
  if (!path) return [];
  const sep = path.includes('\\') ? '\\' : '/';
  const parts = path.split(sep).filter(Boolean);
  const crumbs: Array<{ label: string; path: string }> = [];
  for (let i = 0; i < parts.length; i++) {
    crumbs.push({
      label: parts[i]!,
      path: parts.slice(0, i + 1).join(sep),
    });
  }
  return crumbs;
}

export function buildVisibleTreeRows(
  childrenByParent: Readonly<Record<string, ReadonlyArray<string>>>,
  expandedDirs: Readonly<Record<string, boolean>>,
  loadingDirs: Readonly<Record<string, boolean>>,
  filterText = '',
): BrowseTreeRow[] {
  const needle = filterText.trim().toLowerCase();
  const rows: BrowseTreeRow[] = [];
  const visited = new Set<string>();

  if (!needle) {
    const walk = (parent: string, depth: number) => {
      const children = childrenByParent[parent];
      if (!children) return;
      for (const path of children) {
        if (visited.has(path)) continue;
        visited.add(path);
        const knownKids = childrenByParent[path];
        const expanded = Boolean(expandedDirs[path]);
        const loading = Boolean(loadingDirs[path]);
        rows.push({
          path,
          name: folderLeafName(path),
          depth,
          expanded,
          loading,
          hasChildren: knownKids === undefined ? null : knownKids.length > 0,
        });
        if (expanded && knownKids && knownKids.length > 0) {
          walk(path, depth + 1);
        }
      }
    };
    walk('', 0);
    return rows;
  }

  // When filtering, memoize subtree matches in O(N) loaded nodes instead of re-walking descendants.
  const memo = new Map<string, boolean>();
  const visiting = new Set<string>();
  const hasMatchInSubtree = (path: string): boolean => {
    const cached = memo.get(path);
    if (cached !== undefined) return cached;
    if (visiting.has(path)) return false;
    visiting.add(path);
    let matched = path.toLowerCase().includes(needle);
    if (!matched) {
      const kids = childrenByParent[path];
      if (kids) {
        for (const k of kids) {
          if (hasMatchInSubtree(k)) {
            matched = true;
            break;
          }
        }
      }
    }
    visiting.delete(path);
    memo.set(path, matched);
    return matched;
  };

  const walkFiltered = (parent: string, depth: number) => {
    const children = childrenByParent[parent];
    if (!children) return;
    for (const path of children) {
      if (visited.has(path)) continue;
      if (!hasMatchInSubtree(path)) continue;
      visited.add(path);
      const knownKids = childrenByParent[path];
      let descendantMatch = false;
      if (knownKids) {
        for (const k of knownKids) {
          if (hasMatchInSubtree(k)) {
            descendantMatch = true;
            break;
          }
        }
      }
      rows.push({
        path,
        name: folderLeafName(path),
        depth,
        expanded: descendantMatch,
        loading: Boolean(loadingDirs[path]),
        hasChildren: knownKids === undefined ? null : knownKids.length > 0,
      });
      if (descendantMatch && knownKids) {
        walkFiltered(path, depth + 1);
      }
    }
  };
  walkFiltered('', 0);
  return rows;
}
