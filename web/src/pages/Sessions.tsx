import { useMemo, useState } from "react";
import { api, type Session, type Tool } from "../api";
import { ExportDialog } from "../components/Export";
import { ago, bytes, num, splitHome, toolNames, TOOLS } from "../format";
import { IconDownload, IconChevron, IconPlus, IconSearch, IconSessions, IconUpload, IconX } from "../icons";
import { useData, useHotkey, useNow, useToast } from "../store";
import { BackupBadge, Check, Empty, Seg, Select, SkeletonRows, Spinner, ToolChip } from "../components/ui";
import { StatsStrip } from "./Overview";

type SortKey = "project" | "device" | "messages" | "last" | "status";
type StatusFilter = "all" | "risk" | "live" | "removed";

const statusRank = (s: Session) => (!s.present ? 4 : !s.lastBackupAt ? 0 : !s.backupCurrent ? 1 : s.live ? 2 : 3);

export function SessionsPage({ query, setQuery, onOpen, selectedKey, onAddDevice }: {
  query: URLSearchParams;
  setQuery: (q: URLSearchParams) => void;
  onOpen: (s: Session) => void;
  selectedKey: string;
  onAddDevice: () => void;
}) {
  const { sessions, devices, overview } = useData();
  const toast = useToast();
  const now = useNow();
  const [search, setSearch] = useState("");
  const [sort, setSort] = useState<{ key: SortKey; dir: 1 | -1 }>({ key: "last", dir: -1 });
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);
  const [exporting, setExporting] = useState(false);
  const device = query.get("device") ?? "";
  const tool = query.get("tool") ?? "";
  const status = (query.get("status") ?? "all") as StatusFilter;

  const set = (k: string, v: string) => {
    const q = new URLSearchParams(query);
    if (v) q.set(k, v); else q.delete(k);
    setQuery(q);
  };

  useHotkey("/", (e) => { e.preventDefault(); document.getElementById("session-search")?.focus(); });

  const key = (s: Session) => `${s.deviceId}|${s.tool}|${s.sessionId}`;

  const rows = useMemo(() => {
    if (!sessions) return null;
    const q = search.trim().toLowerCase();
    const list = sessions.filter((s) => {
      if (device && s.deviceId !== device) return false;
      if (tool && s.tool !== tool) return false;
      if (status === "risk" && !(s.present && !s.backupCurrent)) return false;
      if (status === "live" && !s.live) return false;
      if (status === "removed" && s.present) return false;
      if (status === "all" && !s.present && !q) return false;
      if (q && !`${s.projectPath} ${s.title} ${s.sessionId} ${s.deviceName}`.toLowerCase().includes(q)) return false;
      return true;
    });
    const cmp: Record<SortKey, (a: Session, b: Session) => number> = {
      project: (a, b) => a.projectPath.localeCompare(b.projectPath),
      device: (a, b) => a.deviceName.localeCompare(b.deviceName),
      messages: (a, b) => a.messageCount - b.messageCount,
      last: (a, b) => a.lastAt - b.lastAt,
      status: (a, b) => statusRank(a) - statusRank(b),
    };
    return list.sort((a, b) => cmp[sort.key](a, b) * sort.dir);
  }, [sessions, search, device, tool, status, sort]);

  const counts = useMemo(() => {
    const base = (sessions ?? []).filter((s) => (!device || s.deviceId === device) && (!tool || s.tool === tool));
    return {
      risk: base.filter((s) => s.present && !s.backupCurrent).length,
      live: base.filter((s) => s.live).length,
      removed: base.filter((s) => !s.present).length,
    };
  }, [sessions, device, tool]);

  const th = (k: SortKey, label: string, cls = "") => (
    <th className={`sortable ${cls}`} aria-sort={sort.key === k ? (sort.dir === 1 ? "ascending" : "descending") : "none"}
      onClick={() => setSort((s) => ({ key: k, dir: s.key === k ? (s.dir === 1 ? -1 : 1) : k === "project" || k === "device" ? 1 : -1 }))}>
      {label}
      {sort.key === k && <IconChevron size={12} className="arrow" style={{ transform: sort.dir === 1 ? "rotate(180deg)" : undefined }} />}
    </th>
  );

  const visibleKeys = (rows ?? []).filter((s) => s.present).map(key);
  const allPicked = visibleKeys.length > 0 && visibleKeys.every((k) => picked.has(k));
  const somePicked = visibleKeys.some((k) => picked.has(k));
  const toggleAll = () => setPicked(allPicked ? new Set() : new Set(visibleKeys));
  const toggle = (k: string) => setPicked((p) => { const n = new Set(p); if (n.has(k)) n.delete(k); else n.add(k); return n; });

  const backupPicked = async () => {
    setBusy(true);
    try {
      const list = (sessions ?? []).filter((s) => picked.has(key(s))).map((s) => ({ deviceId: s.deviceId, tool: s.tool, sessionId: s.sessionId }));
      await api.backup({ sessions: list, force: true });
      toast({ kind: "info", title: `Backing up ${list.length} session${list.length === 1 ? "" : "s"}`, detail: "Progress is on the Jobs page." });
      setPicked(new Set());
    } catch (e) {
      toast({ kind: "err", title: "Backup failed to start", detail: (e as Error).message });
    } finally { setBusy(false); }
  };

  const devMap = new Map(devices.map((d) => [d.id, d]));
  const filtered = device || tool || status !== "all" || search;

  return (
    <div className="page">
      {overview && <StatsStrip />}

      <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center" }}>
        <div className="search">
          <IconSearch size={14} />
          <input id="session-search" className="input" placeholder="Filter by path, title or id" value={search}
            onChange={(e) => setSearch(e.target.value)} onKeyDown={(e) => e.key === "Escape" && setSearch("")} />
          {!search && <kbd>/</kbd>}
        </div>
        <Seg<StatusFilter> label="Status" value={status} onChange={(v) => set("status", v === "all" ? "" : v)} options={[
          { value: "all", label: "All" },
          { value: "risk", label: <>Needs backup {counts.risk > 0 && <span className="badge warn" style={{ height: 17, padding: "0 5px" }}>{counts.risk}</span>}</> },
          { value: "live", label: <>Live {counts.live > 0 && <span style={{ color: "var(--text-3)" }}>{counts.live}</span>}</> },
          { value: "removed", label: <>Removed {counts.removed > 0 && <span style={{ color: "var(--text-3)" }}>{counts.removed}</span>}</> },
        ]} />
        <span style={{ flex: 1 }} />
        <Select label="Tool" value={tool} onChange={(v) => set("tool", v)}>
          <option value="">All tools</option>
          {TOOLS.map((t) => <option key={t.id} value={t.id}>{t.label}</option>)}
        </Select>
        <Select label="Device" value={device} onChange={(v) => set("device", v)}>
          <option value="">All devices</option>
          {devices.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
        </Select>
      </div>

      <div className="table-wrap">
        <div className="table-scroll">
          <table className="data">
            <thead>
              <tr>
                <th style={{ width: 36, paddingRight: 0 }}><Check label="Select all" checked={allPicked ? true : somePicked ? "mixed" : false} onChange={toggleAll} /></th>
                {th("project", "Project", "grow")}
                <th className="hide-sm hide-md">Tool</th>
                {th("device", "Device", "hide-sm")}
                {th("messages", "Messages", "r hide-sm hide-md")}
                {th("last", "Last active", "hide-sm")}
                {th("status", "Backup", "hide-sm")}
              </tr>
            </thead>
            {rows === null ? <SkeletonRows cols={7} classes={["", "grow", "hide-sm hide-md", "hide-sm", "hide-sm hide-md", "hide-sm", "hide-sm"]} /> : (
              <tbody className="rows-in">
                {rows.map((s, i) => {
                  const k = key(s);
                  const [pre, rest] = splitHome(s.projectPath, devMap.get(s.deviceId)?.home);
                  return (
                    <tr key={k} className={`${k === selectedKey ? "selected" : ""} ${s.present ? "" : "removed"}`}
                      style={{ animationDelay: `${Math.min(i, 14) * 18}ms` }}
                      onClick={() => onOpen(s)} tabIndex={0} onKeyDown={(e) => e.key === "Enter" && onOpen(s)}>
                      <td style={{ paddingRight: 0 }}>{s.present && <Check label="Select" checked={picked.has(k)} onChange={() => toggle(k)} />}</td>
                      <td className="grow">
                        <div className="cell-project">
                          <span className="path"><span className="dim">{pre}</span>{rest || (pre ? "" : "/")}</span>
                          {s.title && <span className="title">{s.title}</span>}
                          <span className="meta-sm"><BackupBadge s={s} now={now} /><span>{s.deviceName} · {ago(s.lastAt, now)}</span></span>
                        </div>
                      </td>
                      <td className="hide-sm hide-md"><ToolChip tool={s.tool} /></td>
                      <td className="hide-sm">
                        <span style={{ display: "inline-flex", alignItems: "center", gap: 7 }}>
                          <span className={`dot ${devMap.get(s.deviceId)?.online ? "on" : ""}`} />{s.deviceName}
                        </span>
                      </td>
                      <td className="r num hide-sm hide-md" style={{ color: "var(--text)" }}>{num(s.messageCount)}</td>
                      <td className="hide-sm" title={new Date(s.lastAt).toLocaleString()}>{ago(s.lastAt, now)}</td>
                      <td className="hide-sm"><BackupBadge s={s} now={now} /></td>
                    </tr>
                  );
                })}
              </tbody>
            )}
          </table>
        </div>
        {rows && rows.length === 0 && (
          devices.length === 0 ? (
            <Empty icon={<IconSessions size={20} />} title="No devices yet"
              action={<button className="btn primary" onClick={onAddDevice}><IconPlus size={14} /> Add your first device</button>}>
              Install the agent on a machine that runs {toolNames}. Its conversations show up here within seconds.
            </Empty>
          ) : filtered ? (
            <Empty icon={<IconSearch size={20} />} title="Nothing matches these filters"
              action={<button className="btn" onClick={() => { setSearch(""); setQuery(new URLSearchParams()); }}><IconX size={13} /> Clear filters</button>}>
              {status === "risk" ? "Every session in this view is backed up." : "Try a different path, device or tool."}
            </Empty>
          ) : (
            <Empty icon={<IconSessions size={20} />} title="No sessions found">The connected agents haven't reported any conversations from {toolNames} yet.</Empty>
          )
        )}
      </div>
      {rows && rows.length > 0 && (
        <div style={{ color: "var(--text-3)", fontSize: 12, marginTop: -8 }}>
          {num(rows.length)} session{rows.length === 1 ? "" : "s"} · {num(rows.reduce((a, s) => a + s.messageCount, 0))} messages · {bytes(rows.reduce((a, s) => a + s.sizeBytes, 0))} on disk
        </div>
      )}

      {picked.size > 0 && (
        <div className="bulkbar" role="toolbar" aria-label="Selection">
          <span style={{ fontWeight: 500 }}>{picked.size} selected</span>
          <button className="btn sm primary" onClick={backupPicked} disabled={busy}>{busy ? <Spinner size={13} /> : <IconUpload size={13} />} Back up</button>
          <button className="btn sm" onClick={() => setExporting(true)}><IconDownload size={13} /> Export</button>
          <button className="btn sm ghost" onClick={() => setPicked(new Set())}>Clear</button>
          {exporting && <ExportDialog target={{ kind: "many", sessions: [...picked].map((k) => { const [deviceId, tool, sessionId] = k.split("|"); return { deviceId, tool: tool as Tool, sessionId }; }) }} onClose={() => setExporting(false)} />}
        </div>
      )}
    </div>
  );
}
