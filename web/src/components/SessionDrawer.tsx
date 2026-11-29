import { useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { api, ApiError, type Device, type FolderIfExists, type FolderMode, type FolderPlan, type Job, type Plan, type Session, type Snapshot, type TransferResult } from "../api";
import { ago, bytes, dateTime, num, osLabel, plural, reasonLabel, shortId, toolLabel, toolUnit } from "../format";
import { IconDownload,
  IconAlert, IconApple, IconArrowRight, IconCheck, IconCircleCheck, IconDuplicate, IconInfo, IconMove, IconTerminal as IconLinux, IconRefresh,
  IconBook, IconRestore, IconUpload, IconX,
} from "../icons";
import { useData, useHotkey, useNow, useToast } from "../store";
import { BackupBadge, CopyButton, Seg, Spinner, Toggle, ToolChip } from "./ui";
import { viewHref } from "../pages/Search";
import { ExportDialog } from "./Export";

const claudeDir = (p: string) => p.replace(/[^a-zA-Z0-9]/g, "-");

/** Default target path: swap the source home prefix for the target's. */
function mapPath(path: string, fromHome: string, toHome: string) {
  if (fromHome && toHome && (path === fromHome || path.startsWith(fromHome + "/"))) return toHome + path.slice(fromHome.length);
  return path;
}

/** Splits two strings into shared prefix, differing middles and shared suffix (snapped to separators). */
function segDiff(a: string, b: string) {
  let i = 0;
  while (i < a.length && i < b.length && a[i] === b[i]) i++;
  // snap the prefix back to the last separator so whole segments change
  while (i > 0 && !"/-_.".includes(a[i - 1])) i--;
  let j = 0;
  while (j < a.length - i && j < b.length - i && a[a.length - 1 - j] === b[b.length - 1 - j]) j++;
  while (j > 0 && !"/-_.".includes(a[a.length - j])) j--;
  return { pre: a.slice(0, i), oldMid: a.slice(i, a.length - j), newMid: b.slice(i, b.length - j), post: a.slice(a.length - j) };
}

function DiffRow({ k, from, to, delay, collide }: { k: string; from: string; to: string; delay: number; collide?: boolean }) {
  if (from === to) {
    return (
      <div className="drow"><div className="k">{k}</div><div className="v"><span className="same"><span>{to} <em>· unchanged</em></span></span></div></div>
    );
  }
  const d = segDiff(from, to);
  const style = { "--d": `${delay}ms` } as CSSProperties;
  return (
    <div className="drow">
      <div className="k">{k}</div>
      <div className="v">
        <span className={`old${collide ? " collide" : ""}`} style={style}><span>{d.pre}<span className="seg-old" style={style}>{d.oldMid}</span>{d.post}</span></span>
        <span className={`new ${collide ? "type" : "wipe"}`} style={{ ...style, ...(collide ? { "--steps": Math.max(8, d.newMid.length), "--dur": `${Math.min(900, d.newMid.length * 22)}ms` } : {}) } as CSSProperties}><span>{d.pre}<span className={`seg-new${collide ? " warn" : ""}`}>{d.newMid}</span>{d.post}</span></span>
      </div>
    </div>
  );
}

const kindLabel: Record<string, string> = {
  "project-path": "project path refs",
  path: "home path refs",
  "project-dir": "folder refs",
  "session-id": "session id refs",
  "db-row": "database rows",
  history: "prompt history",
  memory: "project memory",
};

type Mode = "restore" | "copy" | "move";
const verbs: Record<Mode, { verb: string; ing: string; done: string; icon: (p: { size?: number }) => React.ReactElement }> = {
  restore: { verb: "Restore", ing: "Restoring", done: "Restored", icon: IconRestore },
  copy: { verb: "Copy", ing: "Copying", done: "Copied", icon: IconDuplicate },
  move: { verb: "Move", ing: "Moving", done: "Moved", icon: IconMove },
};
const trimSlash = (p: string) => p.replace(/\/+$/, "");

/** The step list of a copy or move job, driven by job.progress. */
function TransferSteps({ job, mode, source, target }: { job: Job; mode: "copy" | "move"; source: string; target: string }) {
  const r = job.result as unknown as TransferResult | undefined;
  const withFolder = !!(job.params as { folder?: unknown } | null)?.folder;
  const f = r?.folder;
  const steps = [
    `Back up on ${source}`,
    ...(withFolder ? [
      r?.folderScan ? `Packed project folder · ${num(r.folderScan.files)} files, ${bytes(r.folderScan.bytes)}` : `Pack project folder on ${source}`,
      f?.skipped ? `Folder already on ${target}, left as is` : f ? `Folder written on ${target} · ${num(f.written)} files${f.existing ? `, ${num(f.existing)} kept` : ""}` : `Write project folder on ${target}`,
    ] : []),
    r?.skipped ? `${target} already has it` : `Write and verify conversation on ${target}`,
    ...(mode === "move" ? [r?.sourceDeleted ? `Removed from ${source}` : `Remove from ${source}`] : []),
  ];
  const ended = job.status === "failed" || job.status === "partial";
  const failedAt = ended ? Math.max(0, job.progress - 1) : -1;
  return (
    <ol className="steps" aria-label={`${verbs[mode].verb} progress`}>
      {steps.map((label, i) => {
        const st = i === failedAt ? (job.status === "partial" ? "warn" : "err")
          : job.status === "done" || i < job.progress ? "done"
          : !ended && i === job.progress ? "active" : "todo";
        return (
          <li key={i} className={st}>
            <span className="mk">{st === "done" ? <IconCheck size={11} /> : st === "active" ? <Spinner size={11} /> : st === "err" ? <IconX size={11} /> : st === "warn" ? <IconAlert size={11} /> : i + 1}</span>
            <span>{label}</span>
          </li>
        );
      })}
    </ol>
  );
}

function Planner({ snapshot, devices, onDone, mode = "restore", source }: {
  snapshot: Snapshot; devices: Device[]; onDone: () => void; mode?: Mode; source?: Session;
}) {
  const V = verbs[mode];
  const transfer = mode !== "restore";
  const toast = useToast();
  const { jobs, upsertJob } = useData();
  const eligible = devices.filter((d) => d.online && (d.tools ?? []).some((t) => t.name === snapshot.tool && t.present));
  const [targetId, setTargetId] = useState<string>(() => (eligible.find((d) => d.id !== snapshot.deviceId) ?? eligible[0])?.id ?? "");
  const target = devices.find((d) => d.id === targetId);
  const suggested = target ? mapPath(snapshot.projectPath, snapshot.home, target.home) : "";
  const [project, setProject] = useState(suggested);
  const [touched, setTouched] = useState(false);
  const [memory, setMemory] = useState(true);
  const [withFolder, setWithFolder] = useState(false);
  const [folderMode, setFolderMode] = useState<FolderMode>("git");
  const [ifExists, setIfExists] = useState<FolderIfExists>("skip");
  const [fplan, setFplan] = useState<FolderPlan | null>(null);
  const [fplanning, setFplanning] = useState(false);
  const fseq = useRef(0);
  const [plan, setPlan] = useState<Plan | null>(null);
  const [planErr, setPlanErr] = useState("");
  const [planning, setPlanning] = useState(false);
  const [jobId, setJobId] = useState("");
  const seq = useRef(0);

  useEffect(() => { if (!touched) setProject(suggested); }, [suggested, touched]);

  // Ask the target agent for a dry run whenever the inputs settle.
  useEffect(() => {
    if (!targetId || !project) { setPlan(null); return; }
    const my = ++seq.current;
    setPlanning(true);
    setPlanErr("");
    const t = window.setTimeout(() => {
      api.plan({ snapshotId: snapshot.id, targetDeviceId: targetId, targetProject: project, includeMemory: memory })
        .then((p) => { if (my === seq.current) setPlan(p); })
        .catch((e: ApiError) => { if (my === seq.current) { setPlan(null); setPlanErr(e.message); } })
        .finally(() => { if (my === seq.current) setPlanning(false); });
    }, 350);
    return () => window.clearTimeout(t);
  }, [snapshot.id, targetId, project, memory]);

  // Preview the project folder transfer when it is turned on.
  useEffect(() => {
    if (mode === "restore" || !withFolder || !targetId || !project) { setFplan(null); return; }
    const my = ++fseq.current;
    setFplanning(true);
    const t = window.setTimeout(() => {
      api.folderPlan({
        mode: mode as "copy" | "move", source: { deviceId: snapshot.deviceId, tool: snapshot.tool, sessionId: snapshot.sessionId },
        targetDeviceId: targetId, targetProject: project, includeMemory: memory, folder: { mode: folderMode, ifExists },
      })
        .then((fp) => { if (my === fseq.current) setFplan(fp); })
        .catch((e: ApiError) => { if (my === fseq.current) setFplan({ sourcePath: snapshot.projectPath, targetPath: project, sourceError: e.message }); })
        .finally(() => { if (my === fseq.current) setFplanning(false); });
    }, 350);
    return () => window.clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [withFolder, targetId, project, folderMode, mode]);

  const job = jobs?.find((j) => j.id === jobId);
  const result = job?.result as unknown as Plan["plan"] | undefined;
  useEffect(() => {
    if (!job) return;
    if (job.status === "done") toast({ kind: "ok", title: `${V.done} to ${target?.name}`, detail: mode === "move" ? `Removed from ${snapshot.deviceName}` : result?.newId ? `New session id ${shortId(result.sessionId)}` : "Session id kept" });
    if (job.status === "partial") toast({ kind: "err", title: `Copied to ${target?.name}, original kept`, detail: job.error });
    if (job.status === "failed") toast({ kind: "err", title: `${V.verb} failed`, detail: job.error });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [job?.status]);

  const apply = async () => {
    try {
      const j = mode === "restore"
        ? await api.restore({ snapshotId: snapshot.id, targetDeviceId: targetId, targetProject: project, includeMemory: memory })
        : await api.transfer({
          mode, source: { deviceId: snapshot.deviceId, tool: snapshot.tool, sessionId: snapshot.sessionId },
          targetDeviceId: targetId, targetProject: project, includeMemory: memory,
          folder: withFolder ? { mode: folderMode, ifExists } : undefined,
        });
      upsertJob(j);
      setJobId(j.id);
    } catch (e) {
      toast({ kind: "err", title: `Could not start the ${V.verb.toLowerCase()}`, detail: (e as Error).message });
    }
  };

  const p = plan?.plan;
  const running = job && (job.status === "running" || job.status === "queued");
  const finished = job && !running;
  const rowsKey = p ? `${p.projectPath}|${p.sessionId}|${targetId}` : "";
  const sameSpot = transfer && targetId === snapshot.deviceId && trimSlash(project) === trimSlash(snapshot.projectPath);
  const liveBlock = mode === "move" && !!source?.live;
  const folderBad = withFolder && (fplanning || !fplan || !!fplan.sourceError || !!fplan.targetError || (fplan.target?.exists && !fplan.target.isDir));
  const blocked = sameSpot || liveBlock || !!folderBad;

  return (
    <div className="planner">
      <div className="fields">
        <div className="field">
          <label>{V.verb} to</label>
          {eligible.length === 0 ? (
            <div className="note warn"><IconAlert size={14} /><span>No online device has {toolLabel(snapshot.tool)} installed. Start an agent there first.</span></div>
          ) : (
            <div className="device-pick" role="group" aria-label="Target device">
              {devices.map((d) => {
                const ok = eligible.includes(d);
                return (
                  <button key={d.id} type="button" disabled={!ok || !!running} aria-pressed={d.id === targetId}
                    onClick={() => { setTargetId(d.id); setTouched(false); setJobId(""); }}>
                    <span className={`dot ${d.online ? "on" : ""}`} />
                    <span className="nm">{d.name}</span>
                    <span className="sub">{d.online ? osLabel(d.os) : "offline"}{d.id === snapshot.deviceId && (transfer ? " · this device" : " · source")}</span>
                  </button>
                );
              })}
            </div>
          )}
        </div>
        {target && (
          <div className="field">
            <label htmlFor="tp">Project path on {target.name}</label>
            <input id="tp" className="input mono" value={project} spellCheck={false} disabled={!!running}
              onChange={(e) => { setProject(e.target.value); setTouched(true); }} />
            <div className="help">
              {touched && project !== suggested
                ? <>Custom path. <button className="btn sm ghost reset-link" title={suggested} onClick={() => setTouched(false)}>Reset to {suggested}</button></>
                : snapshot.home !== target.home ? <>Home rewritten <code>{snapshot.home}</code> → <code>{target.home}</code></> : "Same home directory on both devices."}
            </div>
          </div>
        )}
        {target && snapshot.tool === "claude-code" && (
          <label style={{ display: "flex", alignItems: "center", gap: 10, cursor: "pointer" }}>
            <Toggle checked={memory} onChange={setMemory} label="Include project memory" />
            <span><span style={{ fontWeight: 500 }}>Bring project memory &amp; CLAUDE.md</span><br /><span style={{ color: "var(--text-3)", fontSize: 12 }}>Only adds files that don't exist on the target.</span></span>
          </label>
        )}
        {target && mode !== "restore" && (
          <div className="folder-opt">
            <label style={{ display: "flex", alignItems: "center", gap: 10, cursor: "pointer" }}>
              <Toggle checked={withFolder} onChange={setWithFolder} label="Bring the project folder" />
              <span><span style={{ fontWeight: 500 }}>Bring the project folder</span><br />
                <span style={{ color: "var(--text-3)", fontSize: 12 }}>Copies the files too. Nothing on {target.name} is overwritten{mode === "move" ? `, and the folder stays on ${snapshot.deviceName}` : ""}.</span></span>
            </label>
            {withFolder && (
              <div className="folder-plan" aria-live="polite">
                {fplanning && !fplan && <div className="note info"><Spinner size={13} /><span>Looking at the folder on {snapshot.deviceName}…</span></div>}
                {fplan?.sourceError && <div className="note warn"><IconAlert size={14} /><span>{fplan.sourceError}</span></div>}
                {fplan?.source && (
                  <div className="fp-row">
                    <div className="fp-k">Sends</div>
                    <div className="fp-v">
                      <div><b className="num">{num(fplan.source.files)}</b> files · <b className="num">{bytes(fplan.source.bytes)}</b>{fplan.source.git && <span className="badge neutral" style={{ height: 18, marginLeft: 6 }}>git repo</span>}{fplanning && <Spinner size={12} />}</div>
                      <Seg<FolderMode> label="Which files" value={folderMode} onChange={setFolderMode} options={[
                        { value: "git", label: "Follow .gitignore" },
                        { value: "all", label: "All but dependencies" },
                      ]} />
                      {(fplan.source.skipped ?? []).length > 0 && (
                        <div className="fp-skip">Left out: {(fplan.source.skipped ?? []).slice(0, 8).map((n) => <code key={n}>{n}</code>)}{(fplan.source.skipped ?? []).length > 8 && <span> and {(fplan.source.skipped ?? []).length - 8} more</span>}</div>
                      )}
                      {(fplan.source.warnings ?? []).map((w, i) => <div key={i} className="note warn"><IconAlert size={14} /><span>{w}</span></div>)}
                      {fplan.source.bytes > 2 * 1024 ** 3 && <div className="note warn"><IconAlert size={14} /><span>That's a lot to send. Check what is included, or switch to following .gitignore.</span></div>}
                    </div>
                  </div>
                )}
                {fplan?.targetError && <div className="note warn"><IconAlert size={14} /><span>{target.name}: {fplan.targetError}</span></div>}
                {fplan?.target && (
                  <div className="fp-row">
                    <div className="fp-k">On {target.name}</div>
                    <div className="fp-v">
                      {!fplan.target.exists ? <div><code>{fplan.targetPath}</code> will be created.</div>
                        : !fplan.target.isDir ? <div className="note warn"><IconAlert size={14} /><span><code>{fplan.targetPath}</code> exists and is a file. Pick another project path.</span></div>
                        : fplan.target.entries === 0 ? <div><code>{fplan.targetPath}</code> exists and is empty.</div>
                        : <>
                            <div><code>{fplan.targetPath}</code> already has {plural(fplan.target.entries, "item")}.</div>
                            <Seg<FolderIfExists> label="If the folder has files" value={ifExists} onChange={setIfExists} options={[
                              { value: "skip", label: "Leave it as is" },
                              { value: "add-missing", label: "Add missing files" },
                            ]} />
                          </>}
                    </div>
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </div>

      {target && (
        <div className="diff" aria-live="polite">
          <div className="diff-head">
            <IconRefresh size={13} />
            Rewrite preview
            <span className="grow" />
            {planning ? <><Spinner size={13} /> asking {target.name}…</> : p ? <span className="badge outline">dry run</span> : null}
          </div>
          {planErr && <div className="notes" style={{ paddingTop: 12 }}><div className="note warn"><IconAlert size={14} /><span>{planErr}</span></div></div>}
          {!planErr && !p && <div className="diff-rows">{[0, 1, 2].map((i) => <div className="drow" key={i}><div className="sk" style={{ width: 70 }} /><div className="sk" style={{ width: `${60 + i * 10}%` }} /></div>)}</div>}
          {p && plan && (
            <div key={rowsKey}>
              <div className="diff-rows">
                <DiffRow k="Device" from={snapshot.deviceName} to={target.name} delay={0} />
                <DiffRow k="Project path" from={snapshot.projectPath} to={p.projectPath} delay={40} />
                {snapshot.tool === "claude-code" && <DiffRow k="Session folder" from={claudeDir(snapshot.projectPath)} to={claudeDir(p.projectPath)} delay={80} />}
                <DiffRow k="Session id" from={p.originalId} to={p.sessionId} delay={120} collide={p.newId} />
              </div>
              {(p.changes ?? []).length > 0 && (
                <div className="counts">
                  {(p.changes ?? []).filter((c) => c.count > 0).map((c, i) => (
                    <span key={i} className="badge neutral" title={`${c.before} → ${c.after}`}>
                      <span className="num">{num(c.count)}</span> {kindLabel[c.kind] ?? c.kind}
                    </span>
                  ))}
                </div>
              )}
              <div className="notes">
                {p.collision === "different" && (target.id === snapshot.deviceId && transfer
                  ? <div className="note info"><IconInfo size={14} /><span>Same device, so the copy gets a new id and never clashes with the original.</span></div>
                  : <div className="note warn"><IconAlert size={14} /><span>A different session with id <code>{shortId(p.originalId)}</code> already exists on {target.name}. This copy gets a new id, so neither is overwritten.</span></div>)}
                {p.collision === "identical" && <div className="note ok"><IconCircleCheck size={14} /><span>{target.name} already has an identical copy. Nothing needs to be written.</span></div>}
                {p.collision === "none" && <div className="note ok"><IconCircleCheck size={14} /><span>No id collision. The session keeps its id.</span></div>}
                {(p.collision === "identical" ? [] : p.warnings ?? [])
                  // The folder transfer creates the project folder, so that warning does not apply.
                  .filter((w) => !(withFolder && w.startsWith("Project folder") && w.includes("does not exist")))
                  .map((w, i) => <div key={i} className="note warn"><IconAlert size={14} /><span>{w}</span></div>)}
                <div className="note info"><IconInfo size={14} /><span>{plural(p.messagesLoaded || snapshot.messageCount, "message")}, {bytes(snapshot.sizeBytes)} compressed{p.filesWritten ? `, ${plural(p.filesWritten, toolUnit(snapshot.tool))} to write` : ""}.</span></div>
              </div>
            </div>
          )}
        </div>
      )}

      {transfer && !job && target && (sameSpot || liveBlock || mode === "move") && (
        <div className="notes" style={{ paddingTop: 12, borderTop: "1px solid var(--line)" }}>
          {sameSpot && <div className="note warn"><IconAlert size={14} /><span>The session is already in this project on {target.name}. Pick another device, or change the project path.</span></div>}
          {liveBlock && <div className="note warn"><IconAlert size={14} /><span>This session is open on {snapshot.deviceName} right now. Close it there before moving; copying works while it is open.</span></div>}
          {mode === "move" && !blocked && (
            <div className="note info"><IconInfo size={14} /><span>
              After {target.name} verifies the copy, the session is deleted from <b>{snapshot.deviceName}</b>. A fresh backup is taken first, and the delete is
              skipped if the session changes in the meantime. Project memory stays on {snapshot.deviceName}.
            </span></div>
          )}
        </div>
      )}

      {job && (
        <div className="notes" style={{ paddingTop: 12, borderTop: "1px solid var(--line)" }}>
          {transfer && <TransferSteps job={job} mode={mode as "copy" | "move"} source={snapshot.deviceName} target={target?.name ?? "target"} />}
          {running && !transfer && <div className="note info"><Spinner size={14} /><span>Restoring on {target?.name}… verifying after write.</span></div>}
          {(job.status === "done" || job.status === "partial") && result && (
            <>
              {!transfer && <div className="note ok"><IconCircleCheck size={14} /><span>{result.skipped ? "Already there; nothing written." : `Written and verified on ${target?.name}.`}</span></div>}
              {mode === "move" && job.status === "done" && <div className="note ok"><IconCircleCheck size={14} /><span>Moved. {snapshot.deviceName} no longer has this session; its last state is kept as a backup.</span></div>}
              {mode === "copy" && <div className="note ok"><IconCircleCheck size={14} /><span>{result.skipped ? `${target?.name} already had an identical copy.` : target?.id === snapshot.deviceId ? `Copied. ${target.name} now has it in both projects.` : `Copied. ${snapshot.deviceName} and ${target?.name} both have the session.`}</span></div>}
              {job.status === "partial" && <div className="note warn"><IconAlert size={14} /><span>{job.error}</span></div>}
              {result.resumeCommand && <div className="resume"><span>{result.resumeCommand}</span><CopyButton text={result.resumeCommand} label="Copy resume command" /></div>}
            </>
          )}
          {job.status === "failed" && <div className="note warn"><IconAlert size={14} /><span>{job.error}</span></div>}
        </div>
      )}

      <div className="drawer-foot" style={{ borderTop: "1px solid var(--line)" }}>
        {finished ? (
          <button className="btn" onClick={onDone}>Done</button>
        ) : (
          <>
            {transfer && <button className="btn" onClick={onDone} disabled={!!running}>Cancel</button>}
            <button className="btn primary" disabled={!p || planning || !!running || (p.skipped && mode !== "move") || !target || blocked}
              onClick={apply}>
              {running ? <><Spinner /> {V.ing}…</> : <><V.icon size={14} /> {V.verb} to {target?.name ?? "…"}</>}
            </button>
          </>
        )}
      </div>
    </div>
  );
}

export function SessionDrawer({ session, onClose, onView }: { session: Session; onClose: () => void; onView: (href: string) => void }) {
  const { devices, refresh } = useData();
  const toast = useToast();
  const now = useNow();
  const [closing, setClosing] = useState(false);
  const [snaps, setSnaps] = useState<Snapshot[] | null>(null);
  const [snapId, setSnapId] = useState("");
  const [restoring, setRestoring] = useState(false);
  const [backingUp, setBackingUp] = useState(false);
  const [xfer, setXfer] = useState<{ mode: "copy" | "move"; snap: Snapshot } | null>(null);
  const [exporting, setExporting] = useState(false);
  const [preparing, setPreparing] = useState<"copy" | "move" | null>(null);
  const dev = devices.find((d) => d.id === session.deviceId);
  const others = devices.filter((d) => d.online && (d.tools ?? []).some((t) => t.name === session.tool && t.present));
  const canTransfer = session.present && !!dev?.online && others.length > 0;

  const close = () => { setClosing(true); window.setTimeout(onClose, 170); };
  useHotkey("Escape", close);

  const load = () => api.snapshots({ device: session.deviceId, tool: session.tool, session: session.sessionId })
    .then((l) => { setSnaps(l); setSnapId((cur) => cur || l[0]?.id || ""); }).catch(() => setSnaps([]));
  useEffect(() => { setSnaps(null); setSnapId(""); setRestoring(false); setXfer(null); load(); /* eslint-disable-next-line */ }, [session.deviceId, session.sessionId]);
  useEffect(() => { load(); /* eslint-disable-next-line */ }, [session.lastBackupAt]);

  const snap = useMemo(() => snaps?.find((s) => s.id === snapId), [snaps, snapId]);

  const backup = async () => {
    setBackingUp(true);
    try {
      await api.backup({ sessions: [{ deviceId: session.deviceId, tool: session.tool, sessionId: session.sessionId }], force: true });
      toast({ kind: "info", title: "Backing up", detail: session.projectPath });
      window.setTimeout(() => { load(); refresh(); setBackingUp(false); }, 1500);
    } catch (e) {
      setBackingUp(false);
      toast({ kind: "err", title: "Backup failed", detail: (e as Error).message });
    }
  };

  // Copy and move start from a fresh backup, so the preview matches what is sent.
  const startTransfer = async (mode: "copy" | "move") => {
    setPreparing(mode);
    setRestoring(false);
    try {
      const snap = await api.prepareTransfer({ mode, source: { deviceId: session.deviceId, tool: session.tool, sessionId: session.sessionId } });
      setXfer({ mode, snap });
      load();
    } catch (e) {
      toast({ kind: "err", title: `Could not prepare the ${mode}`, detail: (e as Error).message });
    } finally {
      setPreparing(null);
    }
  };

  return (
    <>
      <div className={`drawer-scrim${closing ? " closing" : ""}`} onClick={close} />
      <aside className={`drawer${closing ? " closing" : ""}`} role="dialog" aria-label="Session details">
        <div className="drawer-head">
          <div className="row">
            <ToolChip tool={session.tool} />
            <BackupBadge s={session} now={now} />
            <span style={{ flex: 1 }} />
            <button className="btn sm ghost icon" aria-label="Close" onClick={close}><IconX size={14} /></button>
          </div>
          <h2>{session.projectPath}</h2>
          {session.title && <div className="title">{session.title}</div>}
        </div>

        <div className="drawer-body">
          <dl className="facts">
            <dt>Device</dt><dd style={{ display: "flex", alignItems: "center", gap: 6 }}>{dev?.os === "darwin" ? <IconApple size={13} /> : <IconLinux size={13} />}{session.deviceName}<span className={`dot ${dev?.online ? "on" : ""}`} style={{ marginLeft: 4 }} /></dd>
            <dt>Session id</dt><dd style={{ display: "flex", alignItems: "center", gap: 4 }}><code>{session.sessionId}</code><CopyButton text={session.sessionId} label="Copy session id" /></dd>
            <dt>Messages</dt><dd className="num">{num(session.messageCount)}</dd>
            <dt>Started</dt><dd>{session.firstAt ? dateTime(session.firstAt) : "—"}</dd>
            <dt>Last active</dt><dd>{ago(session.lastAt, now)}</dd>
            <dt>On disk</dt><dd>{bytes(session.sizeBytes)}</dd>
          </dl>

          {!xfer && (
            <div className="xfer-actions">
              <button className="btn primary" disabled={!snaps?.length} onClick={() => snaps?.[0] && onView(viewHref(snaps[0].id))}
                title={snaps && !snaps.length ? "Back it up first; the viewer reads backups" : undefined}>
                <IconBook size={14} /> Read conversation
              </button>
              <button className="btn" disabled={!snaps?.length} onClick={() => setExporting(true)}
                title={snaps && !snaps.length ? "Back it up first; exports read backups" : "Download as Markdown or HTML"}>
                <IconDownload size={14} /> Export
              </button>
              {exporting && snaps?.[0] && <ExportDialog target={{ kind: "one", snapshot: snaps[0].id, label: `${session.title || shortId(session.sessionId)} · latest backup, ${dateTime(snaps[0].createdAt)}` }} onClose={() => setExporting(false)} />}
              <button className="btn" onClick={() => startTransfer("copy")} disabled={!canTransfer || !!preparing}
                title={!session.present ? "No longer on its device" : !dev?.online ? "Device is offline" : undefined}>
                {preparing === "copy" ? <Spinner size={13} /> : <IconDuplicate size={14} />} Copy to…
              </button>
              <button className="btn" onClick={() => startTransfer("move")} disabled={!canTransfer || !!preparing}
                title={!session.present ? "No longer on its device" : !dev?.online ? "Device is offline" : session.live ? "Open right now; close it before moving" : undefined}>
                {preparing === "move" ? <Spinner size={13} /> : <IconMove size={14} />} Move to…
              </button>
              <span className="hint">{preparing ? `Backing up from ${session.deviceName}…`
                : !session.present ? "Removed from its device. Restore a snapshot below."
                : !dev?.online ? `${session.deviceName} is offline.`
                : "Copy keeps it here. Move deletes it here once the other device has verified it."}</span>
            </div>
          )}
          {xfer && (
            <div>
              <div className="section-title">{xfer.mode === "copy" ? "Copy" : "Move"} this session</div>
              <Planner key={xfer.mode + xfer.snap.id} snapshot={xfer.snap} devices={devices} mode={xfer.mode} source={session}
                onDone={() => { setXfer(null); refresh(); }} />
            </div>
          )}

          <div>
            <div className="section-title">
              Snapshots <span className="n">{snaps ? snaps.length : ""}</span>
              <span style={{ flex: 1 }} />
              <button className="btn sm" onClick={backup} disabled={backingUp || !session.present || !dev?.online}
                title={!dev?.online ? "Device is offline" : undefined}>
                {backingUp ? <Spinner size={13} /> : <IconUpload size={13} />} Back up now
              </button>
            </div>
            {snaps === null ? (
              <div style={{ display: "grid", gap: 10, padding: 10 }}>{[0, 1].map((i) => <div key={i} className="sk" style={{ width: `${70 - i * 20}%` }} />)}</div>
            ) : snaps.length === 0 ? (
              <div className="note info" style={{ padding: "6px 10px" }}><IconInfo size={14} /><span>No backups yet. Back it up first; restore works from a snapshot.</span></div>
            ) : (
              <div className="timeline" role="listbox" aria-label="Snapshots">
                {snaps.slice(0, 12).map((s, i) => (
                  <button key={s.id} className="snap" role="option" aria-selected={s.id === snapId} onClick={() => { setSnapId(s.id); }}>
                    <span className="rail"><i /></span>
                    <span>
                      <div className="when">{dateTime(s.createdAt)}{i === 0 && <span className="badge neutral" style={{ marginLeft: 8, height: 18 }}>latest</span>}</div>
                      <div className="meta">{plural(s.messageCount, "message")} · {reasonLabel(s.reason)}</div>
                    </span>
                    <span className="size">{bytes(s.sizeBytes)}</span>
                  </button>
                ))}
              </div>
            )}
          </div>

          {snap && !restoring && !xfer && (
            <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
              <button className="btn" onClick={() => setRestoring(true)}>
                <IconRestore size={14} /> Restore this snapshot <IconArrowRight size={13} />
              </button>
              <button className="btn ghost" onClick={() => onView(viewHref(snap.id))}><IconBook size={14} /> Read this snapshot</button>
            </div>
          )}
          {snap && restoring && !xfer && <Planner key={snap.id} snapshot={snap} devices={devices} onDone={() => setRestoring(false)} />}
        </div>
      </aside>
    </>
  );
}
