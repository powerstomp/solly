export function joinVirtPath(dir: string, filename: string): string {
  if (!dir) return filename;
  const sep = dir.includes('/') && !dir.includes('\\') ? '/' : '\\';
  return dir.endsWith(sep) ? `${dir}${filename}` : `${dir}${sep}${filename}`;
}
