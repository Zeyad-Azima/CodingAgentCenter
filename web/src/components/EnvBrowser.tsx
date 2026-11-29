import { useEffect, useMemo, useState } from "react";
import { api, envArchiveURL, envFileURL, type EnvBackup, type EnvFile, type EnvFileContent, type EnvListing, type EnvSource, type Tool } from "../api";
import { bytes, dateTime, num, toolLabel } from "../format";
import { IconAlert, IconChevronRight, IconDownload, IconFolder, IconSearch, IconX } from "../icons";
import { useHotkey } from "../store";
import { Select, Spinner } from "./ui";

const MCP_FILE = ".cac/claude-mcp-servers.json";

type Node = { name: string; path: string; dir: boolean; file?: EnvFile; kids: Node[]; files: number; size: number };

/** Files as a tree. Claude Code's MCP servers show as a top-level "MCP servers" file. */
function buildTree(files: EnvFile[], order: string[]): Node[] {
  const root: Node = { name: "", path: "", dir: true, kids: [], files: 0, size: 0 };
  const dirs = new Map<string, Node>([["", root]]);
  const dirFor = (p: string): Node => {
    const hit = dirs.get(p);
    if (hit) return hit;
    const i = p.lastIndexOf("/");
    const parent = dirFor(i < 0 ? "" : p.slice(0, i));
    const n: Node = { name: p.slice(i + 1), path: p, dir: true, kids: [], files: 0, size: 0 };
    parent.kids.push(n);
    dirs.set(p, n);
    return n;
  };
  for (const f of files) {
    if (f.dir) { dirFor(f.path); continue; }
    if (f.path === MCP_FILE) { root.kids.push({ name: "MCP servers", path: f.path, dir: false, file: f, kids: [], files: 1, size: f.size }); continue; }
    const i = f.path.lastIndexOf("/");
    dirFor(i < 0 ? "" : f.path.slice(0, i)).kids.push({ name: f.path.slice(i + 1), path: f.path, dir: false, file: f, kids: [], files: 1, size: f.size });
  }
  const total = (n: Node): void => {
    for (const k of n.kids) { if (k.dir) total(k); n.files += k.files; n.size += k.size; }
    n.kids.sort((a, b) => (a.dir === b.dir ? a.name.localeCompare(b.name) : a.dir ? -1 : 1));
  };
  total(root);
  const rank = (n: Node) => { const i = order.indexOf(n.dir || n.path !== MCP_FILE ? n.path : "MCP servers"); return i < 0 ? 999 : i; };
  root.kids.sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name));
  return root.kids;
}

/** Browse an agent's setup on a device, live or in a stored backup: files, contents, downloads. */
export function EnvBrowser({ deviceId, deviceName, tool, online, versions, onClose }: {
  deviceId: string; deviceName: string; tool: Tool; online: boolean; versions: EnvBackup[]; onClose: () => void;
}) {
  useHotkey("Escape", onClose);
  const [src, setSrc] = useState<string>(online ? "live" : versions[0]?.id ?? "");
  const source: EnvSource = src === "live" ? { kind: "live", deviceId, tool } : { kind: "backup", id: src };
  const [listing, setListing] = useState<EnvListing | null>(null);
  const [loadErr, setLoadErr] = useState("");
  const [open, setOpen] = useState<Set<string>>(new Set());
  const [filter, setFilter] = useState("");
  const [sel, setSel] = useState<string>("");
  const [file, setFile] = useState<EnvFileContent | null>(null);
  const [fileErr, setFileErr] = useState("");
  const [fileBusy, setFileBusy] = useState(false);

  useEffect(() => {
    let live = true;
    setListing(null); setLoadErr(""); setFile(null); setFileErr("");
    api.envFiles(source).then((l) => { if (live) setListing(l); }).catch((e) => { if (live) setLoadErr((e as Error).message); });
    return () => { live = false; };
  }, [src]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!sel) return;
    let live = true;
    setFileBusy(true); setFileErr(""); setFile(null);
    api.envFile(source, sel).then((f) => { if (live) setFile(f); }).catch((e) => { if (live) setFileErr((e as Error).message); }).finally(() => { if (live) setFileBusy(false); });
    return () => { live = false; };
  }, [sel, src]); // eslint-disable-line react-hooks/exhaustive-deps

  const order = useMemo(() => listing?.scan.items.map((i) => i.name) ?? [], [listing]);
  const tree = useMemo(() => buildTree(listing?.files ?? [], order), [listing, order]);
  const matches = useMemo(() => {
    const q = filter.trim().toLowerCase();
    if (!q || !listing) return null;
    return listing.files.filter((f) => !f.dir && (f.path.toLowerCase().includes(q) || (f.path === MCP_FILE && "mcp servers".includes(q))));
  }, [filter, listing]);
  const fileCount = listing?.files.filter((f) => !f.dir).length ?? 0;

  const toggle = (p: string) => setOpen((o) => { const n = new Set(o); if (n.has(p)) n.delete(p); else n.add(p); return n; });

  const row = (n: Node, depth: number): React.ReactNode => {
    if (!n.dir) {
      return (
        <button key={n.path} className={`eb-row file${sel === n.path ? " on" : ""}`} style={{ paddingLeft: 10 + depth * 14 + 18 }} onClick={() => setSel(n.path)} title={n.path}>
          <span className="eb-name">{n.name}{n.file?.link && <span className="eb-link"> → {n.file.link}</span>}</span>
          <span className="eb-size">{n.file?.link ? "link" : bytes(n.size)}</span>
        </button>
      );
    }
    const isOpen = open.has(n.path);
    return (
      <div key={n.path} role="group">
        <div className="eb-row dir" style={{ paddingLeft: 10 + depth * 14 }}>
          <button className="eb-dir-btn" onClick={() => toggle(n.path)} aria-expanded={isOpen}>
            <span className={`eb-chev${isOpen ? " open" : ""}`}><IconChevronRight size={12} /></span>
            <IconFolder size={13} />
            <span className="eb-name">{n.name}</span>
            <span className="eb-size">{num(n.files)} {n.files === 1 ? "file" : "files"}</span>
          </button>
          {n.files > 0 && <a className="eb-dl" href={envArchiveURL(source, [n.path])} download title={`Download ${n.path} as .tar.gz`} aria-label={`Download ${n.path}`}><IconDownload size={13} /></a>}
        </div>
        {isOpen && n.kids.map((k) => row(k, depth + 1))}
      </div>
    );
  };

  const sourceLabel = src === "live" ? "live" : `backup from ${dateTime(versions.find((v) => v.id === src)?.createdAt ?? 0)}`;

  return (
    <div className="overlay" onMouseDown={onClose}>
      <div className="dialog eb" role="dialog" aria-label={`${toolLabel(tool)} setup on ${deviceName}`} onMouseDown={(e) => e.stopPropagation()}>
        <div className="eb-head">
          <div className="eb-title">
            <h2>{toolLabel(tool)} on {deviceName}</h2>
            <span className="mono-path">{listing ? `${listing.scan.root} · ${num(fileCount)} files · ${bytes(listing.scan.bytes)}` : " "}</span>
          </div>
          <Select label="Show" value={src} onChange={(v) => { setSrc(v); setSel(""); }}>
            {online && <option value="live">Live now</option>}
            {versions.map((v, i) => <option key={v.id} value={v.id}>{i === 0 ? "Latest backup" : "Backup"} · {dateTime(v.createdAt)}</option>)}
          </Select>
          <a className={`btn sm${listing ? "" : " disabled"}`} href={listing ? envArchiveURL(source) : undefined} download><IconDownload size={13} /> Download all</a>
          <button className="btn sm ghost icon" aria-label="Close" onClick={onClose}><IconX size={14} /></button>
        </div>
        <div className="eb-body">
          <div className="eb-side">
            <label className="eb-filter"><IconSearch size={13} /><input className="input" placeholder="Filter files" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Filter files" /></label>
            <div className="eb-tree">
              {loadErr ? <p className="eb-msg err"><IconAlert size={13} /> {loadErr}</p>
                : !listing ? <p className="eb-msg"><Spinner size={13} /> {src === "live" ? `Asking ${deviceName}…` : "Reading the backup…"}</p>
                : matches ? (matches.length === 0 ? <p className="eb-msg">No file matches.</p> : matches.map((f) => (
                  <button key={f.path} className={`eb-row file${sel === f.path ? " on" : ""}`} style={{ paddingLeft: 12 }} onClick={() => setSel(f.path)} title={f.path}>
                    <span className="eb-name">{f.path === MCP_FILE ? "MCP servers" : f.path}</span><span className="eb-size">{bytes(f.size)}</span>
                  </button>)))
                : tree.length === 0 ? <p className="eb-msg">Nothing here.</p>
                : tree.map((n) => row(n, 0))}
              {listing?.truncated && <p className="eb-msg">Only the first {num(listing.files.length)} files are listed.</p>}
            </div>
          </div>
          <div className="eb-view" aria-live="polite">
            {!sel ? (
              <div className="eb-empty">
                <IconFolder size={18} />
                <p>Pick a file to read it. Folders download as <code>.tar.gz</code> with the arrow next to them.</p>
                <p className="sub">Showing the {sourceLabel} copy. Login files and conversations are never part of it.</p>
              </div>
            ) : (
              <>
                <div className="eb-file-head">
                  <code className="eb-path">{sel === MCP_FILE ? "MCP servers (from ~/.claude.json)" : sel}</code>
                  {file && <span className="sub">{bytes(file.size)} · {file.mode}{file.modTime ? ` · ${dateTime(file.modTime)}` : ""}</span>}
                  <span className="grow" />
                  <a className="btn sm" href={envFileURL(source, sel)} download><IconDownload size={13} /> Download</a>
                </div>
                {!!file?.secrets?.length && (
                  <div className="eb-warn"><IconAlert size={13} /><span>Looks like it holds a key or token: {file.secrets.map((s) => s.replace(/^.* (line \d+)/, "$1")).join(", ")}. Anyone who can open this dashboard or use a read API key can read it.</span></div>
                )}
                {fileBusy ? <p className="eb-msg"><Spinner size={13} /> Reading…</p>
                  : fileErr ? <p className="eb-msg err"><IconAlert size={13} /> {fileErr}</p>
                  : file?.link ? <p className="eb-msg">A link to <code>{file.link}</code>.</p>
                  : file && file.encoding !== "utf-8" ? <p className="eb-msg">Binary file ({bytes(file.size)}). Use Download.</p>
                  : file && <pre className="eb-pre">{file.content || " "}</pre>}
              </>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
