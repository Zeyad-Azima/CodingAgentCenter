import { Login } from "./components/Login";
import { useCallback, useEffect, useRef, useState } from "react";
import { api, type Session } from "./api";
import { CommandPalette } from "./components/CommandPalette";
import { EnrollDialog } from "./components/EnrollDialog";
import { SessionDrawer } from "./components/SessionDrawer";
import { Spinner, Toasts } from "./components/ui";
import {
  IconApple, IconBackups, IconBook, IconDevices, IconJobs, IconTerminal as IconLinux, IconLogo, IconOverview, IconPlus, IconSearch, IconSessions, IconSettings, IconUpload,
} from "./icons";
import { BackupsPage } from "./pages/Backups";
import { DevicesPage } from "./pages/Devices";
import { JobsPage } from "./pages/Jobs";
import { OverviewPage } from "./pages/Overview";
import { SessionsPage } from "./pages/Sessions";
import { SearchPage } from "./pages/Search";
import { ApiPage } from "./pages/Api";
import { SettingsPage } from "./pages/Settings";
import { ViewerPage } from "./pages/Viewer";
import { DataProvider, ToastProvider, useData, useHotkey, usePath, useToast } from "./store";

const NAV = [
  { path: "/", label: "Overview", icon: IconOverview, key: "o" },
  { path: "/sessions", label: "Sessions", icon: IconSessions, key: "s" },
  { path: "/search", label: "Search", icon: IconSearch, key: "f" },
  { path: "/devices", label: "Devices", icon: IconDevices, key: "d" },
  { path: "/backups", label: "Backups", icon: IconBackups, key: "b" },
  { path: "/jobs", label: "Jobs", icon: IconJobs, key: "j" },
  { path: "/api", label: "API", icon: IconBook, key: "a" },
  { path: "/settings", label: "Settings", icon: IconSettings, key: "," },
];

const isMac = /Mac|iPhone|iPad/.test(navigator.platform);

function Shell() {
  const [path, nav] = usePath();
  const { devices, overview, sessions, jobs, connected } = useData();
  const toast = useToast();
  const [palette, setPalette] = useState(false);
  const [enroll, setEnroll] = useState(false);
  const [open, setOpen] = useState<{ deviceId: string; tool: string; sessionId: string } | null>(null);
  const [starting, setStarting] = useState(false);
  const gPressed = useRef(0);

  const [pathname, search] = path.split("?");
  const query = new URLSearchParams(search ?? "");
  const setQuery = (q: URLSearchParams) => {
    const s = q.toString();
    history.replaceState(null, "", pathname + (s ? "?" + s : ""));
    dispatchEvent(new PopStateEvent("popstate"));
  };

  const openSession = useCallback((s: Session) => setOpen({ deviceId: s.deviceId, tool: s.tool, sessionId: s.sessionId }), []);
  const current = open && sessions?.find((s) => s.deviceId === open.deviceId && s.sessionId === open.sessionId && s.tool === open.tool);

  const backupAll = useCallback(async () => {
    setStarting(true);
    try {
      await api.backup({});
      toast({ kind: "info", title: "Backing up changed sessions", detail: "Unchanged sessions are skipped. Follow progress on Jobs." });
    } catch (e) {
      toast({ kind: "err", title: "Backup failed to start", detail: (e as Error).message });
    } finally { setStarting(false); }
  }, [toast]);
  const addDevice = useCallback(() => setEnroll(true), []);

  useHotkey("k", () => setPalette((p) => !p), { meta: true });
  useHotkey("g", () => { gPressed.current = Date.now(); });
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      if (Date.now() - gPressed.current > 900 || e.key === "g") return;
      const t = e.target as HTMLElement;
      if (t.tagName === "INPUT" || t.tagName === "SELECT") return;
      const item = NAV.find((n) => n.key === e.key);
      if (item) { nav(item.path); gPressed.current = 0; }
    };
    addEventListener("keydown", on);
    return () => removeEventListener("keydown", on);
  }, [nav]);

  const viewing = pathname === "/view";
  const active = viewing ? NAV[1] : NAV.find((n) => (n.path === "/" ? pathname === "/" : pathname.startsWith(n.path))) ?? NAV[0];
  const risk = (overview?.stats.unprotected ?? 0) + (overview?.stats.outOfDate ?? 0);
  const alerts = overview?.alerts ?? [];
  const runningJobs = (jobs ?? []).filter((j) => j.status === "running" || j.status === "queued").length;
  const devName = query.get("device") ? devices.find((d) => d.id === query.get("device"))?.name : "";

  let page;
  if (viewing) page = <ViewerPage query={query} setQuery={setQuery} nav={nav} onOpenSession={setOpen} />;
  else switch (active.path) {
    case "/sessions": page = <SessionsPage query={query} setQuery={setQuery} onOpen={openSession} selectedKey={open ? `${open.deviceId}|${open.tool}|${open.sessionId}` : ""} onAddDevice={addDevice} />; break;
    case "/devices": page = <DevicesPage nav={nav} onAddDevice={addDevice} />; break;
    case "/backups": page = <BackupsPage onOpen={openSession} />; break;
    case "/search": page = <SearchPage query={query} setQuery={setQuery} nav={nav} />; break;
    case "/jobs": page = <JobsPage />; break;
    case "/settings": page = <SettingsPage />; break;
    case "/api": page = <ApiPage />; break;
    default: page = <OverviewPage nav={nav} onOpen={openSession} onAddDevice={addDevice} backupAll={backupAll} />;
  }

  return (
    <div className="app">
      <aside className="sidebar">
        <div className="brand"><span className="brand-mark"><IconLogo size={15} style={{ color: "#fff" }} /></span>CodingAgentCenter</div>
        <nav className="nav" aria-label="Main">
          {NAV.map((n) => (
            <a key={n.path} href={n.path} className={n === active ? "active" : ""} aria-current={n === active ? "page" : undefined}
              onClick={(e) => { e.preventDefault(); nav(n.path); }}>
              <n.icon />{n.label}
              {n.path === "/sessions" && sessions && <span className={`count${risk ? " warn" : ""}`} title={risk ? `${risk} need a backup` : undefined}>{risk ? risk : sessions.filter((s) => s.present).length}</span>}
              {n.path === "/" && alerts.length > 0 && <span className={`count ${alerts.some((a) => a.severity === "error") ? "err" : "warn"}`} title={`${alerts.length} ${alerts.length === 1 ? "problem needs" : "problems need"} attention`}>{alerts.length}</span>}
              {n.path === "/jobs" && runningJobs > 0 && <span className="count" style={{ color: "var(--accent-hi)" }}><Spinner size={12} /></span>}
            </a>
          ))}
        </nav>
        <div className="side-label">Devices<button aria-label="Add device" title="Add device" onClick={addDevice}><IconPlus size={13} /></button></div>
        <div className="side-devices">
          {devices.map((d) => (
            <a key={d.id} href={`/sessions?device=${d.id}`} className="side-dev" onClick={(e) => { e.preventDefault(); nav(`/sessions?device=${d.id}`); }}>
              <span className={`dot ${d.online ? "on" : ""}`} />
              <span style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{d.name}</span>
              <span className="os">{d.os === "darwin" ? <IconApple size={13} /> : <IconLinux size={13} />}</span>
            </a>
          ))}
          {overview && devices.length === 0 && <button className="btn ghost sm" style={{ justifyContent: "flex-start" }} onClick={addDevice}><IconPlus size={13} /> Add a device</button>}
        </div>
        <div className="side-foot">
          <button className="cmdk-hint" onClick={() => setPalette(true)}>
            <IconSearch size={14} /> Search
            <span className="kbds"><kbd>{isMac ? "⌘" : "Ctrl"}</kbd><kbd>K</kbd></span>
          </button>
          <div className="conn" title={connected ? "Receiving live updates" : "Reconnecting to server"}>
            <span className={`dot ${connected ? "on" : ""}`} style={{ width: 6, height: 6, boxShadow: "none" }} />
            {connected ? "Live" : "Reconnecting…"}
          </div>
        </div>
      </aside>

      <main className="main">
        <header className="topbar">
          <h1>{viewing ? "Conversation" : active.label}{devName && !viewing && <span className="sub">· {devName}</span>}</h1>
          <button className="btn ghost hide-sm" onClick={() => setPalette(true)}><IconSearch size={14} /> Search <kbd>{isMac ? "⌘K" : "Ctrl K"}</kbd></button>
          {active.path === "/devices"
            ? <button className="btn primary" onClick={addDevice}><IconPlus size={14} /> Add device</button>
            : <button className="btn primary" onClick={backupAll} disabled={starting || !devices.some((d) => d.online)}>
                {starting ? <Spinner /> : <IconUpload size={14} />} Back up all
              </button>}
        </header>
        <nav className="mobilenav" aria-label="Main">
          {NAV.map((n) => (
            <a key={n.path} href={n.path} className={n === active ? "active" : ""} onClick={(e) => { e.preventDefault(); nav(n.path); }}><n.icon size={14} />{n.label}</a>
          ))}
        </nav>
        <div className="content" key={viewing ? "/view" : active.path}>{page}</div>
      </main>

      {current && <SessionDrawer key={`${current.deviceId}|${current.sessionId}`} session={current} onClose={() => setOpen(null)}
        onView={(href) => { setOpen(null); nav(href); }} />}
      {palette && <CommandPalette onClose={() => setPalette(false)} nav={nav} openSession={openSession} backupAll={backupAll} addDevice={addDevice} />}
      {enroll && <EnrollDialog onClose={() => setEnroll(false)} />}
    </div>
  );
}

export default function App() {
  const [auth, setAuth] = useState<"loading" | "in" | "out">("loading");
  const check = () => api.auth().then((a) => setAuth(a.loggedIn ? "in" : "out")).catch(() => setAuth("in"));
  useEffect(() => {
    check();
    const on = () => setAuth("out");
    addEventListener("cac:unauthorized", on);
    return () => removeEventListener("cac:unauthorized", on);
  }, []);
  if (auth === "loading") return null;
  if (auth === "out") return <Login onDone={() => setAuth("in")} />;
  return (
    <ToastProvider render={(list, dismiss) => <Toasts list={list} dismiss={dismiss} />}>
      <DataProvider><Shell /></DataProvider>
    </ToastProvider>
  );
}
