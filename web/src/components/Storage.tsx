import { useEffect, useRef, useState } from "react";
import { api, ApiError, type RetentionPolicy, type RetentionPreview, type Session, type Storage } from "../api";
import { ago, bytes, num, splitHome } from "../format";
import { IconAlert, IconTrash } from "../icons";
import { useData, useNow, useToast } from "../store";
import { Spinner, Toggle, ToolChip } from "./ui";

/** Disk meter: backups, index and cache, everything else on the disk, free. */
function Meter({ st }: { st: Storage }) {
  const total = st.diskTotal ?? st.backupsBytes + st.indexBytes;
  const free = st.diskFree ?? 0;
  const other = Math.max(0, total - free - st.backupsBytes - st.indexBytes);
  const segs = [
    { k: "backups", label: "Backups", v: st.backupsBytes },
    { k: "index", label: "Search index and cache", v: st.indexBytes },
    ...(st.diskTotal ? [{ k: "other", label: "Other files on this disk", v: other }] : []),
  ];
  const pct = (v: number) => (total ? Math.max(v > 0 ? 0.4 : 0, (v / total) * 100) : 0);
  return (
    <div className="meter-wrap">
      <div className="meter" role="img" aria-label={segs.map((s) => `${s.label} ${bytes(s.v)}`).join(", ") + (st.diskTotal ? `, ${bytes(free)} free` : "")}>
        {segs.map((s) => <i key={s.k} className={s.k} style={{ width: `${pct(s.v)}%` }} title={`${s.label}: ${bytes(s.v)}`} />)}
      </div>
      <ul className="meter-legend">
        {segs.map((s) => <li key={s.k}><span className={`sw ${s.k}`} />{s.label}<b>{bytes(s.v)}</b></li>)}
        {st.diskTotal ? <li><span className="sw free" />Free<b>{bytes(free)}</b></li> : null}
      </ul>
    </div>
  );
}

function NumField({ value, onChange, label, max = 10000 }: { value: number; onChange: (v: number) => void; label: string; max?: number }) {
  return (
    <input className="input num-field" type="number" min={0} max={max} inputMode="numeric" aria-label={label} value={value}
      onChange={(e) => onChange(Math.max(0, Math.min(max, Math.floor(Number(e.target.value) || 0))))} />
  );
}

export function StoragePanel({ onOpen }: { onOpen: (s: Session) => void }) {
  const { overview, sessions, jobs, upsertJob } = useData();
  const toast = useToast();
  const now = useNow();
  const [st, setSt] = useState<Storage | null>(null);
  const [rules, setRules] = useState<RetentionPolicy | null>(null);
  const [pv, setPv] = useState<RetentionPreview | null>(null);
  const [saving, setSaving] = useState(false);
  const [confirm, setConfirm] = useState(false);
  const [jobId, setJobId] = useState("");
  const seq = useRef(0);
  const stamp = overview?.stats.snapshots;

  const load = () => api.storage().then((s) => { setSt(s); setRules((r) => r ?? s.retention); setPv((p) => p ?? s.preview ?? null); }).catch(() => {});
  useEffect(() => { load(); /* eslint-disable-next-line */ }, [stamp]);

  const saved = st?.retention;
  const dirty = !!rules && !!saved && JSON.stringify(rules) !== JSON.stringify(saved);

  useEffect(() => {
    if (!rules) return;
    const my = ++seq.current;
    const t = window.setTimeout(() => api.previewRetention(rules).then((p) => { if (my === seq.current) setPv(p); }).catch(() => {}), 250);
    return () => window.clearTimeout(t);
  }, [rules]);

  const job = jobs?.find((j) => j.id === jobId);
  const running = job && (job.status === "running" || job.status === "queued");
  useEffect(() => {
    if (!job || running) return;
    if (job.status === "done") {
      const r = job.result as { deleted?: number; freedBytes?: number } | undefined;
      toast({ kind: "ok", title: `Removed ${num(r?.deleted ?? 0)} old ${r?.deleted === 1 ? "backup" : "backups"}`, detail: `Freed ${bytes(r?.freedBytes ?? 0)}` });
    } else if (job.status === "failed") toast({ kind: "err", title: "Cleanup failed", detail: job.error });
    setJobId("");
    setPv(null);
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [job?.status]);

  const save = async (next: RetentionPolicy) => {
    setSaving(true);
    try {
      const p = await api.saveRetention(next);
      setRules(p);
      setSt((s) => (s ? { ...s, retention: p } : s));
      toast({ kind: "ok", title: p.enabled ? "Cleanup rules saved" : "Automatic cleanup turned off", detail: p.enabled ? "Old backups are removed once a day." : "Every backup is kept." });
    } catch (e) {
      toast({ kind: "err", title: "Could not save", detail: (e as ApiError).message });
    } finally { setSaving(false); }
  };
  const run = async () => {
    setConfirm(false);
    try { const j = await api.runRetention(); upsertJob(j); setJobId(j.id); }
    catch (e) { toast({ kind: "err", title: "Could not start the cleanup", detail: (e as ApiError).message }); }
  };
  const openSession = (x: Storage["topSessions"][number]) => {
    const s = sessions?.find((y) => y.deviceId === x.deviceId && y.tool === x.tool && y.sessionId === x.sessionId);
    if (s) onOpen(s);
  };

  if (!st || !rules) {
    return <section className="panel storage"><div style={{ padding: 16, display: "grid", gap: 12 }}><div className="sk" style={{ width: "30%" }} /><div className="sk" style={{ height: 10 }} /><div className="sk" style={{ width: "60%" }} /></div></section>;
  }
  const maxDev = Math.max(1, ...st.devices.map((d) => d.bytes));
  const lowDisk = st.diskTotal && st.diskFree !== undefined && st.diskFree / st.diskTotal < 0.1;
  const set = (k: keyof RetentionPolicy) => (v: number) => setRules({ ...rules, [k]: v });

  return (
    <>
      <section className="panel storage">
        <div className="panel-head">
          <h2>Storage</h2>
          {st.diskTotal ? <span className="muted">{bytes(st.diskFree ?? 0)} free of {bytes(st.diskTotal)}</span> : null}
        </div>
        <div className="storage-body">
          <Meter st={st} />
          {lowDisk && <div className="note warn"><IconAlert size={14} /><span>The disk is almost full. Turn on cleanup rules below, or move the data folder to a bigger disk.</span></div>}
          <div className="storage-cols">
            <div>
              <h3>By device</h3>
              <ul className="bars">
                {st.devices.map((d) => (
                  <li key={d.deviceId}>
                    <span className="nm">{d.name}</span>
                    <span className="bar"><i style={{ width: `${(d.bytes / maxDev) * 100}%` }} /></span>
                    <span className="v">{bytes(d.bytes)}</span>
                    <span className="n">{num(d.snapshots)} {d.snapshots === 1 ? "backup" : "backups"}</span>
                  </li>
                ))}
                {st.devices.length === 0 && <li className="muted">No backups yet.</li>}
              </ul>
            </div>
            <div>
              <h3>Largest sessions</h3>
              <ul className="top-sessions">
                {st.topSessions.map((x) => {
                  const [pre, rest] = splitHome(x.projectPath);
                  const live = sessions?.some((y) => y.deviceId === x.deviceId && y.tool === x.tool && y.sessionId === x.sessionId);
                  return (
                    <li key={`${x.deviceId}|${x.tool}|${x.sessionId}`}>
                      <button disabled={!live} onClick={() => openSession(x)} title={x.title || x.projectPath}>
                        <ToolChip tool={x.tool} />
                        <span className="p"><span className="pre">{pre}</span>{rest}</span>
                        <span className="d">{x.deviceName}</span>
                        <span className="v">{bytes(x.bytes)}<small>{num(x.snapshots)}×</small></span>
                      </button>
                    </li>
                  );
                })}
              </ul>
            </div>
          </div>
        </div>
      </section>

      <section className="panel retention">
        <div className="panel-head">
          <h2>Cleanup rules</h2>
          {st.lastCleanup > 0 && <span className="muted">Last cleanup {ago(st.lastCleanup, now)}</span>}
        </div>
        <div className="retention-body">
          <label className="ret-toggle">
            <Toggle checked={rules.enabled} onChange={(v) => save({ ...rules, enabled: v })} label="Delete old backups automatically" />
            <span><span className="t">Delete old backups automatically</span><br />
              <span className="d">{rules.enabled ? "Runs once a day." : "Off: every backup is kept forever."} The latest backup of every session is never deleted, including sessions you moved or deleted.</span></span>
          </label>
          <p className="ret-rules">
            Keep the newest <NumField label="Newest backups per session" value={rules.keepLast} onChange={set("keepLast")} /> backups of each session,
            one per day for <NumField label="Days" value={rules.days} onChange={set("days")} /> days,
            one per week for <NumField label="Weeks" value={rules.weeks} onChange={set("weeks")} /> weeks,
            and one per month for <NumField label="Months" value={rules.months} onChange={set("months")} /> months.
          </p>
          <div className="ret-foot">
            <span className="ret-preview" aria-live="polite">
              {pv && (pv.delete === 0
                ? <>These rules keep all {num(pv.keep)} backups.</>
                : <>These rules remove <b>{num(pv.delete)}</b> of {num(pv.delete + pv.keep)} backups from {num(pv.sessions)} {pv.sessions === 1 ? "session" : "sessions"} and free <b>{bytes(pv.freeBytes + pv.orphanSize)}</b>.</>)}
            </span>
            {dirty && <button className="btn" onClick={() => setRules(saved!)} disabled={saving}>Reset</button>}
            {dirty && <button className="btn primary" onClick={() => save(rules)} disabled={saving}>{saving ? <Spinner /> : null} Save rules</button>}
            {!dirty && rules.enabled && (confirm
              ? <>
                  <button className="btn" onClick={() => setConfirm(false)}>Cancel</button>
                  <button className="btn danger-solid" onClick={run}><IconTrash size={14} /> Delete {num(pv?.delete ?? 0)} backups</button>
                </>
              : <button className="btn" disabled={!!running || !pv || pv.delete + pv.orphanSize === 0} onClick={() => setConfirm(true)}>
                  {running ? <><Spinner /> Cleaning up…</> : <><IconTrash size={14} /> Clean up now</>}
                </button>)}
          </div>
        </div>
      </section>
    </>
  );
}
