import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Session } from "../api";
import { ago, displayPath, num, shortId, toolLabel } from "../format";
import {
  IconBackups, IconDevices, IconJobs, IconOverview, IconPlus, IconSearch, IconSessions, IconSettings, IconUpload,
} from "../icons";
import { useData } from "../store";

export interface Command {
  id: string;
  group: string;
  label: ReactNode;
  text: string; // searchable text
  icon: ReactNode;
  end?: ReactNode;
  run: () => void;
}

function score(text: string, q: string): number {
  if (!q) return 1;
  const t = text.toLowerCase();
  const words = q.toLowerCase().split(/\s+/).filter(Boolean);
  let s = 0;
  for (const w of words) {
    const i = t.indexOf(w);
    if (i < 0) return 0;
    s += i === 0 || /[\s/·-]/.test(t[i - 1]) ? 3 : 1;
  }
  return s;
}

export function CommandPalette({ onClose, nav, openSession, backupAll, addDevice }: {
  onClose: () => void;
  nav: (p: string) => void;
  openSession: (s: Session) => void;
  backupAll: () => void;
  addDevice: () => void;
}) {
  const { sessions, devices } = useData();
  const [q, setQ] = useState("");
  const [sel, setSel] = useState(0);
  const listRef = useRef<HTMLDivElement>(null);

  const commands = useMemo<Command[]>(() => {
    const go = (p: string) => () => { nav(p); onClose(); };
    const base: Command[] = [
      { id: "a-backup", group: "Actions", label: "Back up everything that changed", text: "back up all backup now sync", icon: <IconUpload />, run: () => { backupAll(); onClose(); } },
      { id: "a-device", group: "Actions", label: "Add a device", text: "add device enroll agent install pair", icon: <IconPlus />, run: () => { addDevice(); onClose(); } },
      { id: "n-overview", group: "Go to", label: "Overview", text: "overview home dashboard", icon: <IconOverview />, end: <kbd>G O</kbd>, run: go("/") },
      { id: "n-sessions", group: "Go to", label: "Sessions", text: "sessions conversations", icon: <IconSessions />, end: <kbd>G S</kbd>, run: go("/sessions") },
      { id: "n-search", group: "Go to", label: "Search conversations", text: "search find conversations messages grep", icon: <IconSearch />, end: <kbd>G F</kbd>, run: go("/search") },
      { id: "n-devices", group: "Go to", label: "Devices", text: "devices machines agents", icon: <IconDevices />, end: <kbd>G D</kbd>, run: go("/devices") },
      { id: "n-backups", group: "Go to", label: "Backups", text: "backups snapshots", icon: <IconBackups />, end: <kbd>G B</kbd>, run: go("/backups") },
      { id: "n-jobs", group: "Go to", label: "Jobs", text: "jobs activity history", icon: <IconJobs />, end: <kbd>G J</kbd>, run: go("/jobs") },
      { id: "n-settings", group: "Go to", label: "Settings", text: "settings preferences schedule", icon: <IconSettings />, run: go("/settings") },
    ];
    const devCmds: Command[] = devices.map((d) => ({
      id: "d-" + d.id, group: "Devices", label: d.name, text: `${d.name} ${d.hostname} device`,
      icon: <span className={`dot ${d.online ? "on" : ""}`} style={{ margin: "0 4px" }} />,
      end: <>{d.sessionCount} sessions</>, run: () => { nav(`/sessions?device=${d.id}`); onClose(); },
    }));
    const sesCmds: Command[] = (sessions ?? []).slice(0, 400).map((s) => ({
      id: `s-${s.deviceId}-${s.sessionId}`, group: "Sessions",
      label: <><span className="mono">{displayPath(s.projectPath, devices.find((d) => d.id === s.deviceId)?.home, 40)}</span><span style={{ color: "var(--text-3)" }}> · {s.title || `${shortId(s.sessionId)} · ${num(s.messageCount)} msgs`}</span></>,
      text: `${s.projectPath} ${s.title} ${s.deviceName} ${toolLabel(s.tool)} ${s.sessionId}`,
      icon: <IconSessions />, end: <>{s.deviceName} · {ago(s.lastAt)}</>,
      run: () => { openSession(s); onClose(); },
    }));
    return [...base, ...devCmds, ...sesCmds];
  }, [sessions, devices, nav, onClose, openSession, backupAll, addDevice]);

  const results = useMemo(() => {
    const scored = commands.map((c) => ({ c, s: score(c.text + " " + c.group, q) })).filter((x) => x.s > 0);
    if (q) scored.sort((a, b) => b.s - a.s);
    const limited = q ? scored.slice(0, 50) : scored.filter((x) => x.c.group !== "Sessions" || scored.indexOf(x) < 18);
    const out = limited.map((x) => x.c);
    if (q.trim()) {
      // Full-text search of every message, offered first when nothing else matches.
      const full: Command = {
        id: "s-fulltext", group: "Search messages", text: q,
        label: <>Search all conversations for <b>“{q.trim()}”</b></>, icon: <IconSearch />, end: <kbd>↵</kbd>,
        run: () => { nav("/search?" + new URLSearchParams({ q: q.trim() })); onClose(); },
      };
      return out.length ? [...out, full] : [full];
    }
    return out;
  }, [commands, q, nav, onClose]);

  useEffect(() => setSel(0), [q]);
  useEffect(() => {
    listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [sel]);

  const onKey = (e: React.KeyboardEvent) => {
    if (e.key === "ArrowDown") { e.preventDefault(); setSel((s) => Math.min(results.length - 1, s + 1)); }
    else if (e.key === "ArrowUp") { e.preventDefault(); setSel((s) => Math.max(0, s - 1)); }
    else if (e.key === "Enter") { e.preventDefault(); results[sel]?.run(); }
    else if (e.key === "Escape") { e.preventDefault(); onClose(); }
  };

  let lastGroup = "";
  return (
    <div className="overlay" onMouseDown={onClose}>
      <div className="palette" role="dialog" aria-label="Command palette" onMouseDown={(e) => e.stopPropagation()} onKeyDown={onKey}>
        <div className="palette-input">
          <IconSearch size={17} style={{ color: "var(--text-3)" }} />
          <input autoFocus placeholder="Search sessions, devices, actions, or any message…" value={q} onChange={(e) => setQ(e.target.value)}
            role="combobox" aria-expanded="true" aria-controls="palette-list" aria-activedescendant={results[sel]?.id} />
          <kbd>esc</kbd>
        </div>
        <div className="palette-list" id="palette-list" role="listbox" ref={listRef}>
          {results.length === 0 && <div className="empty" style={{ padding: 32 }}><p>No matches for “{q}”.</p></div>}
          {results.map((c, i) => {
            const head = c.group !== lastGroup ? <div className="palette-group">{c.group}</div> : null;
            lastGroup = c.group;
            return (
              <div key={c.id}>
                {head}
                <div id={c.id} className="palette-item" role="option" aria-selected={i === sel}
                  onMouseMove={() => setSel(i)} onClick={() => c.run()}>
                  {c.icon}<span className="lbl">{c.label}</span>{c.end && <span className="end">{c.end}</span>}
                </div>
              </div>
            );
          })}
        </div>
        <div className="palette-foot">
          <span><kbd>↑</kbd><kbd>↓</kbd> navigate</span>
          <span><kbd>↵</kbd> open</span>
          <span style={{ marginLeft: "auto" }}>{(sessions ?? []).length} sessions indexed</span>
        </div>
      </div>
    </div>
  );
}
