import { useEffect, useMemo, useState } from "react";
import { api, type Device, type ProjectBackup, type ProjectBackups, type ProjectRestorePlan } from "../api";
import { bytes, dateTime, num, reasonLabel } from "../format";
import { IconAlert, IconFolder, IconRestore, IconX } from "../icons";
import { useData, useHotkey, useToast } from "../store";
import { Seg, Select, Spinner } from "./ui";

type Group = { key: string; deviceId: string; deviceName: string; path: string; versions: ProjectBackup[] };

/** Backups → Project folders: the stored copies of project folders, newest per folder, with restore. */
export function ProjectsPanel() {
  const { jobs } = useData();
  const [data, setData] = useState<ProjectBackups | null>(null);
  const [restoring, setRestoring] = useState<Group | null>(null);
  // Refresh when a backup, cleanup or off-site restore finishes.
  const stamp = jobs?.filter((j) => ["backup", "prune", "offsite-restore"].includes(j.kind) && j.status !== "running" && j.status !== "queued")
    .reduce((m, j) => Math.max(m, j.updatedAt), 0);
  useEffect(() => { api.projectBackups().then(setData).catch(() => {}); }, [stamp]);

  const groups = useMemo(() => {
    const m = new Map<string, Group>();
    for (const b of data?.backups ?? []) { // newest first from the server
      const key = b.deviceId + "|" + b.projectPath;
      const g = m.get(key) ?? { key, deviceId: b.deviceId, deviceName: b.deviceName, path: b.projectPath, versions: [] };
      g.versions.push(b);
      m.set(key, g);
    }
    return [...m.values()];
  }, [data]);

  if (!data || (!data.settings.enabled && data.count === 0)) return null;

  return (
    <section className="panel projects-panel">
      <div className="panel-head">
        <h2>Project folders</h2>
        <span className="sub">{data.count ? `${num(groups.length)} ${groups.length === 1 ? "folder" : "folders"} · ${num(data.count)} ${data.count === 1 ? "copy" : "copies"} · ${bytes(data.storedBytes)} stored` : ""}</span>
        <span className="grow" />
        {!data.settings.enabled && <span className="badge neutral">Turned off in Settings</span>}
      </div>
      {groups.length === 0 ? (
        <div className="pj-empty"><IconFolder size={16} /><span>No project folders backed up yet. They're copied with the next backup run; unchanged folders are skipped after that.</span></div>
      ) : (
        <div className="table-scroll">
          <table className="data">
            <thead><tr><th className="grow">Folder</th><th className="hide-sm">Device</th><th className="hide-sm">Latest copy</th><th className="r hide-md">Copies</th><th className="r hide-sm">Files</th><th className="r">Size</th><th aria-label="Actions" /></tr></thead>
            <tbody>
              {groups.slice(0, 300).map((g) => {
                const b = g.versions[0];
                return (
                  <tr key={g.key} className="no-hover">
                    <td className="grow"><div className="cell-project"><span className="path">{g.path}</span><span className="title"><span className="show-sm">{dateTime(b.createdAt)} · </span>{b.mode === "git" ? "Follows .gitignore" : "All but dependencies"} · {bytes(b.bytes)} unpacked</span></div></td>
                    <td className="hide-sm">{g.deviceName}</td>
                    <td className="hide-sm" style={{ color: "var(--text)", whiteSpace: "nowrap" }}>{dateTime(b.createdAt)}</td>
                    <td className="r num hide-md">{g.versions.length}</td>
                    <td className="r num hide-sm">{num(b.files)}</td>
                    <td className="r num">{bytes(b.sizeBytes)}</td>
                    <td className="r"><button className="btn sm" onClick={() => setRestoring(g)}><IconRestore size={13} /> Restore</button></td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {restoring && <RestoreFolderDialog group={restoring} onClose={() => setRestoring(null)} />}
    </section>
  );
}

function RestoreFolderDialog({ group, onClose }: { group: Group; onClose: () => void }) {
  const { devices, upsertJob } = useData();
  const toast = useToast();
  useHotkey("Escape", onClose);
  const online = devices.filter((d: Device) => d.online);
  const [version, setVersion] = useState(group.versions[0].id);
  const [device, setDevice] = useState(online.find((d) => d.id === group.deviceId)?.id ?? online[0]?.id ?? "");
  const [path, setPath] = useState("");
  const [edited, setEdited] = useState(false);
  const [ifExists, setIfExists] = useState<"skip" | "add-missing">("skip");
  const [plan, setPlan] = useState<ProjectRestorePlan | null>(null);
  const [planning, setPlanning] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  // Ask the target what is at the path (debounced while typing).
  useEffect(() => {
    if (!device) return;
    setPlanning(true);
    const t = window.setTimeout(() => {
      api.projectRestorePlan(version, { targetDeviceId: device, targetPath: edited ? path : "" })
        .then((p) => { setPlan(p); if (!edited) setPath(p.targetPath); setErr(""); })
        .catch((e) => setErr((e as Error).message))
        .finally(() => setPlanning(false));
    }, edited ? 450 : 0);
    return () => window.clearTimeout(t);
  }, [version, device, edited ? path : "", edited]); // eslint-disable-line react-hooks/exhaustive-deps

  const t = plan?.target;
  const blocked = !device || !path || (t?.exists && !t.isDir) || !!plan?.targetError;
  const go = async () => {
    setBusy(true); setErr("");
    try {
      const j = await api.projectRestore(version, { targetDeviceId: device, targetPath: path, ifExists });
      upsertJob(j);
      toast({ kind: "ok", title: "Restoring the folder", detail: `Into ${path} on ${devices.find((d) => d.id === device)?.name}. Follow it in Jobs.` });
      onClose();
    } catch (e) { setErr((e as Error).message); }
    finally { setBusy(false); }
  };

  return (
    <div className="overlay" onMouseDown={onClose}>
      <div className="dialog" role="dialog" aria-label="Restore project folder" onMouseDown={(e) => e.stopPropagation()}>
        <div className="dialog-head">
          <div style={{ display: "flex", alignItems: "center" }}>
            <h2 style={{ flex: 1 }}>Restore project folder</h2>
            <button className="btn sm ghost icon" aria-label="Close" onClick={onClose}><IconX size={14} /></button>
          </div>
          <p><code>{group.path}</code> from {group.deviceName}. Nothing already on the target is overwritten.</p>
        </div>
        <div className="dialog-body">
          <label className="field"><span>Copy</span>
            <Select label="Copy" value={version} onChange={setVersion}>
              {group.versions.map((v, i) => <option key={v.id} value={v.id}>{dateTime(v.createdAt)} · {num(v.files)} files · {bytes(v.bytes)}{i === 0 ? " (latest)" : ""}{v.reason !== "manual" && v.reason !== "scheduled" ? ` · ${reasonLabel(v.reason)}` : ""}</option>)}
            </Select>
          </label>
          {online.length === 0 ? (
            <div className="note warn"><IconAlert size={14} /><span>No device is online. Start an agent to restore onto it.</span></div>
          ) : (
            <>
              <label className="field"><span>Device</span>
                <Select label="Device" value={device} onChange={(v) => { setDevice(v); setEdited(false); }}>
                  {online.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
                </Select>
              </label>
              <label className="field"><span>Folder on that device</span>
                <input className="input mono" value={path} spellCheck={false} onChange={(e) => { setPath(e.target.value); setEdited(true); }} />
              </label>
              <div className="pj-target" aria-live="polite">
                {planning && <span className="pj-checking"><Spinner size={12} /> Checking…</span>}
                {plan?.targetError && <div className="note warn"><IconAlert size={14} /><span>{plan.targetError}</span></div>}
                {t && !planning && (!t.exists ? <span>The folder doesn't exist yet and will be created.</span>
                  : !t.isDir ? <div className="note warn"><IconAlert size={14} /><span>That path is a file. Pick another folder.</span></div>
                  : t.entries === 0 ? <span>The folder exists and is empty.</span>
                  : <>
                      <span>The folder already has {num(t.entries)} {t.entries === 1 ? "item" : "items"}.</span>
                      <Seg<"skip" | "add-missing"> label="If the folder has files" value={ifExists} onChange={setIfExists} options={[
                        { value: "skip", label: "Leave it as is" },
                        { value: "add-missing", label: "Add missing files" },
                      ]} />
                    </>)}
              </div>
            </>
          )}
          {err && <div className="err-text" role="alert">{err}</div>}
        </div>
        <div className="dialog-foot">
          <button className="btn ghost" onClick={onClose}>Cancel</button>
          <button className="btn primary" disabled={busy || !!blocked || planning} onClick={go}>{busy ? <Spinner /> : <IconRestore size={14} />} Restore</button>
        </div>
      </div>
    </div>
  );
}
