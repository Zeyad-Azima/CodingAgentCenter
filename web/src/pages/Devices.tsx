import { useEffect, useState } from "react";
import { api, type Device } from "../api";
import { CopyButton, Empty, Spinner, ToolChip } from "../components/ui";
import { ago, num, osLabel } from "../format";
import { IconApple, IconDevices, IconTerminal as IconLinux, IconAlert, IconPencil, IconPlus, IconRefresh, IconTrash, IconUpload } from "../icons";
import { useData, useNow, useToast } from "../store";

export function DevicesPage({ nav, onAddDevice }: { nav: (p: string) => void; onAddDevice: () => void }) {
  const { devices, overview, refresh, jobs, upsertJob } = useData();
  const [updateCmd, setUpdateCmd] = useState(`curl -fsSL ${location.origin}/install.sh | sh`);
  const needsManual = devices.some((d) => d.update === "manual");
  useEffect(() => { if (needsManual) api.settings().then((s) => setUpdateCmd(s.updateCommand ?? `curl -fsSL ${s.publicUrl}/install.sh | sh`)).catch(() => {}); }, [needsManual]);
  const updating = (jobs ?? []).find((j) => j.kind === "agent-update" && (j.status === "running" || j.status === "queued"));
  const updatingIds = new Set(((updating?.params as { devices?: string[] } | null)?.devices) ?? []);
  const outdated = devices.filter((d) => d.update === "available");
  const toast = useToast();
  const now = useNow();
  const [renaming, setRenaming] = useState("");
  const [name, setName] = useState("");
  const [confirmDel, setConfirmDel] = useState("");
  const [busy, setBusy] = useState("");

  if (!overview) return <div className="page"><div className="dev-grid">{[0, 1].map((i) => <div key={i} className="dev-card" style={{ height: 210 }}><div className="sk" style={{ width: "40%" }} /></div>)}</div></div>;

  const saveName = async (id: string) => {
    if (name.trim()) await api.renameDevice(id, name.trim()).catch((e) => toast({ kind: "err", title: "Rename failed", detail: e.message }));
    setRenaming("");
    refresh(["overview", "sessions"]);
  };

  const backup = async (id: string) => {
    setBusy(id);
    try {
      await api.backup({ devices: [id] });
      toast({ kind: "info", title: "Backup started", detail: "Only sessions that changed are uploaded." });
    } catch (e) { toast({ kind: "err", title: "Backup failed", detail: (e as Error).message }); }
    setBusy("");
  };

  const update = async (ids: string[]) => {
    try {
      upsertJob(await api.updateAgents(ids));
      toast({ kind: "info", title: ids.length === 1 ? "Updating the agent" : "Updating agents", detail: "Each agent downloads the new build, checks it and restarts. Takes a few seconds." });
    } catch (e) { toast({ kind: "err", title: "Update failed to start", detail: (e as Error).message }); }
  };

  const remove = async (id: string) => {
    await api.deleteDevice(id).catch((e) => toast({ kind: "err", title: "Remove failed", detail: e.message }));
    setConfirmDel("");
    refresh();
  };

  return (
    <div className="page">
      {devices.length === 0 ? (
        <div className="panel">
          <Empty icon={<IconDevices size={20} />} title="No devices connected"
            action={<button className="btn primary" onClick={onAddDevice}><IconPlus size={14} /> Add a device</button>}>
            Run the one-line installer on each Linux or macOS machine. Pairing takes a one-time code and about ten seconds.
          </Empty>
        </div>
      ) : (
        <>
        {outdated.length > 0 && (
          <div className="panel upd-banner">
            <IconRefresh size={16} />
            <div className="upd-text">
              <b>{outdated.length === 1 ? `The agent on ${outdated[0].name} is out of date` : `${outdated.length} agents are out of date`}</b>
              <span>The server has a newer agent build. Updating takes a few seconds per device and doesn't touch your sessions.</span>
            </div>
            <button className="btn primary" disabled={!!updating} onClick={() => update(outdated.map((d) => d.id))}>
              {updating ? <Spinner /> : <IconRefresh size={14} />} {outdated.length === 1 ? "Update" : "Update all"}
            </button>
          </div>
        )}
        <div className="dev-grid">
          {devices.map((d) => {
            const total = d.backedUp + d.stale;
            return (
              <article key={d.id} className="dev-card">
                <div className="top">
                  <div className="os-tile">{d.os === "darwin" ? <IconApple size={18} /> : <IconLinux size={18} />}</div>
                  <div style={{ minWidth: 0, flex: 1 }}>
                    {renaming === d.id ? (
                      <input className="input" autoFocus value={name} onChange={(e) => setName(e.target.value)} style={{ height: 28, width: "100%" }}
                        onBlur={() => saveName(d.id)} onKeyDown={(e) => { if (e.key === "Enter") saveName(d.id); if (e.key === "Escape") setRenaming(""); }} />
                    ) : (
                      <div className="nm" style={{ display: "flex", alignItems: "center", gap: 8 }}>
                        {d.name}
                        <span className={`badge ${d.online ? "ok" : "neutral"}`}><span className={`dot ${d.online ? "on" : ""}`} style={{ boxShadow: "none" }} />{d.online ? "Online" : "Offline"}</span>
                      </div>
                    )}
                    <div className="host" title={d.home}>{d.hostname} · {osLabel(d.os)} {d.arch} · {d.home.length > 34 ? d.home.slice(0, 12) + "…" + d.home.slice(-21) : d.home}</div>
                  </div>
                </div>

                <div className="kv">
                  <div><span>Sessions</span><span>{num(d.sessionCount)}</span></div>
                  <div><span>Last backup</span><span>{ago(d.lastBackup, now)}</span></div>
                  <div><span>{d.online ? "Agent" : "Last seen"}</span><span title={d.agentBuild ? `build ${d.agentBuild}` : undefined}>{d.online ? `v${d.agentVersion}` : ago(d.lastSeen, now)}</span></div>
                </div>
                <AgentUpdate d={d} busy={updatingIds.has(d.id)} disabled={!!updating} updateCmd={updateCmd} onUpdate={() => update([d.id])} />

                <div>
                  <div style={{ display: "flex", justifyContent: "space-between", fontSize: 12, color: "var(--text-3)", marginBottom: 6 }}>
                    <span>Protection</span>
                    <span>{total ? <><span style={{ color: "#4cc38a" }}>{d.backedUp} protected</span>{d.stale > 0 && <> · <span style={{ color: "var(--warn)" }}>{d.stale} need backup</span></>}</> : "no sessions"}</span>
                  </div>
                  <div className="protect">
                    {total > 0 && <><i className="a" style={{ width: `${(d.backedUp / total) * 100}%`, borderRadius: d.stale ? undefined : 6 }} />{d.stale > 0 && <i className="b" style={{ width: `${(d.stale / total) * 100}%`, borderRadius: d.backedUp ? "0 6px 6px 0" : 6 }} />}</>}
                  </div>
                </div>

                <div className="tools">
                  {(d.tools ?? []).length === 0 && <span style={{ color: "var(--text-3)", fontSize: 12 }}>Waiting for the agent to report tools…</span>}
                  {[...(d.tools ?? [])].sort((a, b) => a.name.localeCompare(b.name)).map((t) => (
                    <span key={t.name} className={`badge ${t.present ? "outline" : "neutral"}`} title={t.lastError || t.dataDir} style={{ opacity: t.present ? 1 : 0.6 }}>
                      <ToolChip tool={t.name} />{t.present ? (t.version ? <span style={{ color: "var(--text-3)" }}>{t.version}</span> : null) : <span style={{ color: "var(--text-3)" }}>not installed</span>}
                      {t.running && <span className="dot live" style={{ width: 6, height: 6 }} title="Running now" />}
                    </span>
                  ))}
                </div>

                <div className="actions">
                  <button className="btn sm" onClick={() => nav(`/sessions?device=${d.id}`)}>View sessions</button>
                  <button className="btn sm" onClick={() => backup(d.id)} disabled={!d.online || busy === d.id}>
                    {busy === d.id ? <Spinner size={13} /> : <IconUpload size={13} />} Back up
                  </button>
                  <span style={{ flex: 1 }} />
                  <button className="btn sm ghost icon" aria-label="Rename" title="Rename" onClick={() => { setRenaming(d.id); setName(d.name); }}><IconPencil size={13} /></button>
                  {confirmDel === d.id ? (
                    <button className="btn sm danger" onClick={() => remove(d.id)} onBlur={() => setConfirmDel("")} autoFocus>Remove device?</button>
                  ) : (
                    <button className="btn sm ghost icon" aria-label="Remove device" title="Remove device (backups are kept)" onClick={() => setConfirmDel(d.id)}><IconTrash size={13} /></button>
                  )}
                </div>
              </article>
            );
          })}
          <button className="dev-card" onClick={onAddDevice}
            style={{ borderStyle: "dashed", alignItems: "center", justifyContent: "center", color: "var(--text-2)", cursor: "pointer", background: "transparent", minHeight: 210, font: "inherit" }}>
            <IconPlus size={20} />
            <span style={{ fontWeight: 500 }}>Add a device</span>
            <span style={{ color: "var(--text-3)", fontSize: 12 }}>Linux or macOS</span>
          </button>
        </div>
        </>
      )}
    </div>
  );
}

function AgentUpdate({ d, busy, disabled, updateCmd, onUpdate }: { d: Device; busy: boolean; disabled: boolean; updateCmd: string; onUpdate: () => void }) {
  if (busy) return <div className="upd-row"><Spinner size={13} /> Updating the agent…</div>;
  switch (d.update) {
    case "available":
      return (
        <div className="upd-row avail">
          <IconRefresh size={13} /> <span>A newer agent is available.</span>
          <button className="btn sm" disabled={disabled} onClick={onUpdate}>Update</button>
        </div>
      );
    case "blocked":
      return <div className="upd-row warn" title={d.updateNote}><IconAlert size={13} /> <span>Newer agent available, but this device can't update itself: {d.updateNote}</span></div>;
    case "manual": {
      const cmd = updateCmd;
      return (
        <div className="upd-manual">
          <div className="upd-row warn"><IconAlert size={13} /> <span>This agent is too old to update itself. Run this once on {d.name}; later updates happen from here.</span></div>
          <div className="upd-cmd"><code>{cmd}</code><CopyButton text={cmd} label="Copy command" /></div>
        </div>
      );
    }
    default:
      return null;
  }
}
