/**
 * Validates a single remote file or directory name (for mkdir / touch / rename).
 * Returns a human-readable error message, or null if valid.
 */
export function validateRemoteEntryName(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return "請輸入名稱";
  }
  if (trimmed === "." || trimmed === "..") {
    return "名稱不可為「.」或「..」";
  }
  if (trimmed.includes("\0")) {
    return "名稱不可包含 NUL 字元";
  }
  if (trimmed.includes("/") || trimmed.includes("\\")) {
    return "名稱不可包含「/」或「\\」路徑分隔字元";
  }
  return null;
}

export function parentPosixPath(p: string): string {
  if (!p || p === "/") return "/";
  const trimmed = p.replace(/\/+$/, "");
  const idx = trimmed.lastIndexOf("/");
  if (idx <= 0) return "/";
  return trimmed.slice(0, idx);
}

export function joinPosixPath(base: string, name: string): string {
  if (name.startsWith("/")) return name;
  if (!base || base === "/") return `/${name}`;
  return `${base.replace(/\/+$/, "")}/${name}`;
}

export function posixSingleQuote(p: string): string {
  return `'${p.replace(/'/g, "'\\''")}'`;
}

export function clampMenuPosition(
  x: number,
  y: number,
  viewportW: number,
  viewportH: number,
  menuW = 216,
  menuH = 300
): { left: number; top: number } {
  return {
    left: Math.max(8, Math.min(x, viewportW - menuW)),
    top: Math.max(8, Math.min(y, viewportH - menuH)),
  };
}
