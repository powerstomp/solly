import type { SearchFolderGroupDto } from '../api/generated/types.gen';
import { folderLeaf } from '../utils/format';

export interface SearchFolderNode {
  folder: SearchFolderGroupDto;
  depth: number;
  parentDir: string;
  rootParentDir: string;
  relativePath: string;
  descendants: SearchFolderGroupDto[];
}

export function normalizeFolderPath(dir: string): string {
  return dir.replaceAll('\\', '/').replace(/\/+$/, '');
}

export function relativeSubfolderPath(ancestorDir: string, targetDir: string): string {
  const normBase = normalizeFolderPath(ancestorDir);
  const normTarget = normalizeFolderPath(targetDir);
  if (!normBase || !normTarget || normTarget.length <= normBase.length) {
    return '';
  }
  if (
    !normTarget.toLowerCase().startsWith(normBase.toLowerCase()) ||
    normTarget[normBase.length] !== '/'
  ) {
    return '';
  }
  return normTarget.slice(normBase.length + 1);
}

export function suggestedNestedDestSubdir(rootParentDir: string, targetDir: string): string {
  if (!rootParentDir) return '';
  const rel = relativeSubfolderPath(rootParentDir, targetDir);
  if (!rel) return '';
  const rootLeaf = folderLeaf(normalizeFolderPath(rootParentDir));
  return rootLeaf ? `${rootLeaf}/${rel}` : rel;
}

export function buildSearchFolderNodes(
  folders: ReadonlyArray<SearchFolderGroupDto>,
): SearchFolderNode[] {
  if (folders.length === 0) return [];

  const entries = folders.map((folder, index) => ({
    folder,
    index,
    normLower: normalizeFolderPath(folder.dir).toLowerCase(),
  }));

  // For each folder i, pick its longest strict ancestor j present in folders.
  const parentIndex = Array.from({ length: entries.length }, () => -1);
  for (let i = 0; i < entries.length; i++) {
    const child = entries[i]!;
    let bestParent = -1;
    let bestLen = -1;
    for (let j = 0; j < entries.length; j++) {
      if (i === j) continue;
      const cand = entries[j]!;
      if (cand.normLower.length <= bestLen) continue;
      if (relativeSubfolderPath(cand.folder.dir, child.folder.dir) !== '') {
        bestParent = j;
        bestLen = cand.normLower.length;
      }
    }
    parentIndex[i] = bestParent;
  }

  const childrenByParent = new Map<number, number[]>();
  const roots: number[] = [];
  for (let i = 0; i < entries.length; i++) {
    const p = parentIndex[i]!;
    if (p < 0) {
      roots.push(i);
    } else {
      const list = childrenByParent.get(p);
      if (list) list.push(i);
      else childrenByParent.set(p, [i]);
    }
  }

  function rootAncestorOf(idx: number): number {
    let cur = idx;
    while (parentIndex[cur]! >= 0) {
      cur = parentIndex[cur]!;
    }
    return cur === idx ? -1 : cur;
  }

  function collectDescendants(idx: number, out: SearchFolderGroupDto[]): void {
    for (const childIdx of childrenByParent.get(idx) ?? []) {
      out.push(entries[childIdx]!.folder);
      collectDescendants(childIdx, out);
    }
  }

  const ordered: SearchFolderNode[] = [];
  function visit(idx: number, depth: number): void {
    const entry = entries[idx]!;
    const pIdx = parentIndex[idx]!;
    const rootIdx = rootAncestorOf(idx);
    const parentDir = pIdx >= 0 ? entries[pIdx]!.folder.dir : '';
    const rootParentDir = rootIdx >= 0 ? entries[rootIdx]!.folder.dir : '';
    const descendants: SearchFolderGroupDto[] = [];
    collectDescendants(idx, descendants);

    ordered.push({
      folder: entry.folder,
      depth,
      parentDir,
      rootParentDir,
      relativePath: pIdx >= 0 ? relativeSubfolderPath(parentDir, entry.folder.dir) : '',
      descendants,
    });

    for (const childIdx of childrenByParent.get(idx) ?? []) {
      visit(childIdx, depth + 1);
    }
  }

  for (const r of roots) {
    visit(r, 0);
  }
  return ordered;
}
