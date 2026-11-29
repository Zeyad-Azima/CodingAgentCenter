import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api, type Device, type Job, type Overview, type Session } from "./api";

interface Data {
  overview: Overview | null;
  sessions: Session[] | null;
  devices: Device[];
  jobs: Job[] | null;
  connected: boolean;
  refresh: (what?: ("overview" | "sessions" | "jobs")[]) => void;
  upsertJob: (j: Job) => void;
}

const Ctx = createContext<Data | null>(null);

export function DataProvider({ children }: { children: ReactNode }) {
  const [overview, setOverview] = useState<Overview | null>(null);
  const [sessions, setSessions] = useState<Session[] | null>(null);
  const [jobs, setJobs] = useState<Job[] | null>(null);
  const [connected, setConnected] = useState(false);
  const pending = useRef(new Set<string>());
  const timer = useRef<number | undefined>(undefined);

  const run = useCallback(() => {
    const p = pending.current;
    pending.current = new Set();
    if (p.has("overview")) api.overview().then(setOverview).catch(() => {});
    if (p.has("sessions")) api.sessions().then(setSessions).catch(() => {});
    if (p.has("jobs")) api.jobs().then(setJobs).catch(() => {});
  }, []);

  // Coalesce bursts of server events into one fetch per resource.
  const refresh = useCallback((what: ("overview" | "sessions" | "jobs")[] = ["overview", "sessions", "jobs"]) => {
    what.forEach((w) => pending.current.add(w));
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(run, 180);
  }, [run]);

  const upsertJob = useCallback((j: Job) => {
    setJobs((cur) => {
      const list = cur ? [...cur] : [];
      const i = list.findIndex((x) => x.id === j.id);
      if (i >= 0) list[i] = j;
      else list.unshift(j);
      return list;
    });
  }, []);

  useEffect(() => {
    refresh();
    let es: EventSource | null = null;
    let retry: number | undefined;
    const connect = () => {
      es = new EventSource("/api/events");
      es.onopen = () => { setConnected(true); refresh(); };
      es.onerror = () => {
        setConnected(false);
        es?.close();
        retry = window.setTimeout(connect, 3000);
      };
      es.onmessage = (m) => {
        const ev = JSON.parse(m.data) as { type: string; data?: Job };
        if (ev.type === "job" && ev.data) {
          upsertJob(ev.data);
          if (ev.data.status !== "running" && ev.data.status !== "queued") refresh(["overview", "sessions"]);
        } else if (ev.type === "devices" || ev.type === "alerts") refresh(["overview"]);
        else if (ev.type === "sessions" || ev.type === "snapshots") refresh(["overview", "sessions"]);
      };
    };
    connect();
    // The stream holds one of the browser's six HTTP/1.1 connections to this host.
    // Release it as soon as the page is hidden or unloaded (including the back/forward
    // cache), otherwise a few navigations or tabs can starve every other request.
    const hide = () => { es?.close(); es = null; window.clearTimeout(retry); };
    const show = (e: PageTransitionEvent) => { if (e.persisted && !es) { connect(); refresh(); } };
    addEventListener("pagehide", hide);
    addEventListener("pageshow", show);
    // Relative times and online state drift; a slow heartbeat keeps them honest.
    const beat = window.setInterval(() => refresh(["overview"]), 30000);
    return () => { hide(); removeEventListener("pagehide", hide); removeEventListener("pageshow", show); window.clearInterval(beat); };
  }, [refresh, upsertJob]);

  const value = useMemo<Data>(() => ({
    overview, sessions, jobs, connected, refresh, upsertJob,
    devices: overview?.devices ?? [],
  }), [overview, sessions, jobs, connected, refresh, upsertJob]);

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useData() {
  const v = useContext(Ctx);
  if (!v) throw new Error("useData outside provider");
  return v;
}

/* ---------- router ---------- */

export function usePath(): [string, (p: string) => void] {
  const [path, setPath] = useState(location.pathname + location.search);
  useEffect(() => {
    const on = () => setPath(location.pathname + location.search);
    addEventListener("popstate", on);
    return () => removeEventListener("popstate", on);
  }, []);
  const nav = useCallback((p: string) => {
    if (p === location.pathname + location.search) return;
    const go = () => { history.pushState(null, "", p); setPath(p); };
    const d = document as Document & { startViewTransition?: (cb: () => void) => void };
    if (d.startViewTransition && !matchMedia("(prefers-reduced-motion: reduce)").matches) d.startViewTransition(go);
    else go();
  }, []);
  return [path, nav];
}

/* ---------- toasts ---------- */

export interface Toast { id: number; kind: "ok" | "err" | "info"; title: string; detail?: string; out?: boolean }
const ToastCtx = createContext<(t: Omit<Toast, "id">) => void>(() => {});

export function ToastProvider({ children, render }: { children: ReactNode; render: (t: Toast[], dismiss: (id: number) => void) => ReactNode }) {
  const [list, setList] = useState<Toast[]>([]);
  const dismiss = useCallback((id: number) => {
    setList((l) => l.map((t) => (t.id === id ? { ...t, out: true } : t)));
    window.setTimeout(() => setList((l) => l.filter((t) => t.id !== id)), 200);
  }, []);
  const push = useCallback((t: Omit<Toast, "id">) => {
    const id = Date.now() + Math.random();
    setList((l) => [...l.slice(-3), { ...t, id }]);
    window.setTimeout(() => dismiss(id), t.kind === "err" ? 8000 : 4500);
  }, [dismiss]);
  return <ToastCtx.Provider value={push}>{children}{render(list, dismiss)}</ToastCtx.Provider>;
}

export const useToast = () => useContext(ToastCtx);

/* ---------- misc hooks ---------- */

export function useHotkey(key: string, fn: (e: KeyboardEvent) => void, opts: { meta?: boolean; enabled?: boolean } = {}) {
  const ref = useRef(fn);
  ref.current = fn;
  useEffect(() => {
    if (opts.enabled === false) return;
    const on = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement;
      const typing = t.tagName === "INPUT" || t.tagName === "TEXTAREA" || t.tagName === "SELECT" || t.isContentEditable;
      if (opts.meta) {
        if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === key) { e.preventDefault(); ref.current(e); }
      } else if (!typing && !e.metaKey && !e.ctrlKey && !e.altKey && e.key === key) {
        ref.current(e);
      }
    };
    addEventListener("keydown", on);
    return () => removeEventListener("keydown", on);
  }, [key, opts.meta, opts.enabled]);
}

export function useNow(ms = 30000) {
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    const t = window.setInterval(() => setNow(Date.now()), ms);
    return () => window.clearInterval(t);
  }, [ms]);
  return now;
}

export async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const ta = document.createElement("textarea");
    ta.value = text;
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    ta.remove();
    return ok;
  }
}
