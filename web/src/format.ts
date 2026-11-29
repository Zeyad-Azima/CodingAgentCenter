export function bytes(n: number): string {
  if (!n) return "0 B";
  const u = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(u.length - 1, Math.floor(Math.log(n) / Math.log(1024)));
  const v = n / 1024 ** i;
  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(1)} ${u[i]}`;
}

export function ago(ms: number, now = Date.now()): string {
  if (!ms) return "never";
  const s = Math.max(0, Math.round((now - ms) / 1000));
  if (s < 45) return "just now";
  const m = Math.round(s / 60);
  if (m < 60) return `${m} min ago`;
  const h = Math.round(m / 60);
  if (h < 24) return `${h} h ago`;
  const d = Math.round(h / 24);
  if (d < 30) return `${d} d ago`;
  return new Date(ms).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
}

export function dateTime(ms: number): string {
  return new Date(ms).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

export function num(n: number): string {
  return n.toLocaleString();
}

/** Every coding agent the agents can back up, in display order. */
export const TOOLS = [
  { id: "claude-code", label: "Claude Code", speaker: "Claude", unit: "file" },
  { id: "opencode", label: "OpenCode", speaker: "OpenCode", unit: "row" },
  { id: "codex", label: "Codex CLI", speaker: "Codex", unit: "file" },
  { id: "gemini", label: "Gemini CLI", speaker: "Gemini", unit: "file" },
  { id: "pi", label: "Pi", speaker: "Pi", unit: "file" },
] as const;
const toolInfo = (t: string) => TOOLS.find((x) => x.id === t);
export const toolLabel = (t: string) => toolInfo(t)?.label ?? t;
/** What the transcript calls the assistant: "Claude", "Codex"… */
export const toolSpeaker = (t: string) => toolInfo(t)?.speaker ?? "Assistant";
/** What an import writes: files, or database rows for OpenCode. */
export const toolUnit = (t: string) => toolInfo(t)?.unit ?? "file";
export const toolNames = TOOLS.map((t) => t.label).join(", ").replace(/, ([^,]*)$/, " and $1");
export const osLabel = (o: string) => (o === "darwin" ? "macOS" : o === "linux" ? "Linux" : o || "unknown");

/** Splits a path into a dim home prefix and the meaningful tail. */
export function splitHome(path: string, home?: string): [string, string] {
  if (home && (path === home || path.startsWith(home + "/"))) return ["~", path.slice(home.length)];
  const m = path.match(/^(\/(?:home|Users)\/[^/]+)(.*)$/);
  if (m) return ["~", m[2]];
  return ["", path];
}

export function shortId(id: string): string {
  if (id.length <= 14) return id;
  return id.slice(0, 8) + "…" + id.slice(-4);
}

export function plural(n: number, one: string, many = one + "s") {
  return `${num(n)} ${n === 1 ? one : many}`;
}

/** "~/a/b/…/y/z" style: home-relative, middle-truncated so the end stays visible. */
export function displayPath(path: string, home?: string, max = 48): string {
  const [pre, rest] = splitHome(path, home);
  const p = pre ? pre + rest : rest;
  if (p.length <= max) return p || "~";
  const keep = max - 1;
  const head = Math.ceil(keep * 0.35);
  return p.slice(0, head) + "…" + p.slice(p.length - (keep - head));
}

const reasons: Record<string, string> = { "pre-copy": "before copy", "pre-move": "before move", "pre-restore": "before restore", offsite: "from off-site" };
/** Human label for a snapshot's reason. */
export const reasonLabel = (r: string) => reasons[r] ?? r;
