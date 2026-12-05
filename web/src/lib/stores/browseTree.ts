export const DEFAULT_FOLDER_CHILD_LIMIT = 200;
export const FOLDER_CHILD_STEP = 200;

export interface BrowseFolderRow {
  kind: 'folder';
  path: string;
  name: string;
  depth: number;
  expanded: boolean;
  loading: boolean;
  /** null = children not fetched yet; true/false once known */
  hasChildren: boolean | null;
}

export interface BrowseMoreRow {
  kind: 'more';
  parentPath: string;
  depth: number;
  shown: number;
  total: number;
  remaining: number;
}

export type BrowseTreeRow = BrowseFolderRow | BrowseMoreRow;

export function treeRowKey(row: BrowseTreeRow): string {
  return row.kind === 'folder' ? row.path : `\0more\0${row.parentPath}`;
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

/** Computes a per-parent limit large enough to keep childPath visible in the slice. */
export function limitIncludingChild(
  children: ReadonlyArray<string>,
  childPath: string,
  currentLimit = DEFAULT_FOLDER_CHILD_LIMIT,
  step = FOLDER_CHILD_STEP,
): number {
  const idx = children.indexOf(childPath);
  if (idx < 0 || idx < currentLimit) {
    return currentLimit;
  }
  const safeStep = Math.max(1, step);
  return Math.ceil((idx + 1) / safeStep) * safeStep;
}

export function buildVisibleTreeRows(
  childrenByParent: ReadonlyMap<string, ReadonlyArray<string>>,
  expandedDirs: ReadonlySet<string>,
  loadingDirs: ReadonlySet<string>,
  filterText = '',
  childLimits: ReadonlyMap<string, number> = new Map(),
): BrowseTreeRow[] {
  const needle = filterText.trim().toLowerCase();
  const rows: BrowseTreeRow[] = [];
  const visited = new Set<string>();

  if (!needle) {
    const walk = (parent: string, depth: number) => {
      const children = childrenByParent.get(parent);
      if (!children || children.length === 0) return;

      const limit = childLimits.get(parent) ?? DEFAULT_FOLDER_CHILD_LIMIT;
      const cap = Math.min(children.length, Math.max(0, limit));

      for (let i = 0; i < cap; i++) {
        const path = children[i]!;
        if (visited.has(path)) continue;
        visited.add(path);
        const knownKids = childrenByParent.get(path);
        const expanded = expandedDirs.has(path);
        rows.push({
          kind: 'folder',
          path,
          name: folderLeafName(path),
          depth,
          expanded,
          loading: loadingDirs.has(path),
          hasChildren: knownKids === undefined ? null : knownKids.length > 0,
        });
        if (expanded && knownKids && knownKids.length > 0) {
          walk(path, depth + 1);
        }
      }

      if (children.length > cap) {
        rows.push({
          kind: 'more',
          parentPath: parent,
          depth,
          shown: cap,
          total: children.length,
          remaining: children.length - cap,
        });
      }
    };
    walk('', 0);
    return rows;
  }

  // Memoize subtree matches in O(N) loaded nodes instead of re-walking descendants.
  const memo = new Map<string, boolean>();
  const visiting = new Set<string>();
  const hasMatchInSubtree = (path: string): boolean => {
    const cached = memo.get(path);
    if (cached !== undefined) return cached;
    if (visiting.has(path)) return false;
    visiting.add(path);
    let matched = path.toLowerCase().includes(needle);
    if (!matched) {
      const kids = childrenByParent.get(path);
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
    const children = childrenByParent.get(parent);
    if (!children || children.length === 0) return;

    const matching: string[] = [];
    for (const path of children) {
      if (hasMatchInSubtree(path)) {
        matching.push(path);
      }
    }
    if (matching.length === 0) return;

    const limit = childLimits.get(parent) ?? DEFAULT_FOLDER_CHILD_LIMIT;
    const cap = Math.min(matching.length, Math.max(0, limit));

    for (let i = 0; i < cap; i++) {
      const path = matching[i]!;
      if (visited.has(path)) continue;
      visited.add(path);
      const knownKids = childrenByParent.get(path);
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
        kind: 'folder',
        path,
        name: folderLeafName(path),
        depth,
        expanded: descendantMatch,
        loading: loadingDirs.has(path),
        hasChildren: knownKids === undefined ? null : knownKids.length > 0,
      });
      if (descendantMatch && knownKids) {
        walkFiltered(path, depth + 1);
      }
    }

    if (matching.length > cap) {
      rows.push({
        kind: 'more',
        parentPath: parent,
        depth,
        shown: cap,
        total: matching.length,
        remaining: matching.length - cap,
      });
    }
  };
  walkFiltered('', 0);
  return rows;
}
