import { ActivityChart } from "../components/ActivityChart";
import { AttentionPanel } from "../components/Alerts";
import { BackupBadge, Empty, ToolChip } from "../components/ui";
import { ago, bytes, displayPath, num, osLabel, shortId, toolLabel, toolNames } from "../format";
import { IconApple, IconArrowRight, IconCircleCheck, IconDevices, IconTerminal as IconLinux, IconPlus, IconShield } from "../icons";
import { useData, useNow } from "../store";
import type { Session } from "../api";
import { JobRow } from "./Jobs";

export function StatsStrip() {
  const { overview } = useData();
  const now = useNow();
  if (!overview) return null;
  const s = overview.stats;
  const protectedN = Math.max(0, s.sessions - s.unprotected - s.outOfDate);
  const pct = s.sessions ? Math.round((protectedN / s.sessions) * 100) : 0;
  return (
    <div className="strip">
      <div>
        <div className="label">Devices online</div>
        <div className="value">{s.online}<small>of {s.devices}</small></div>
      </div>
      <div>
        <div className="label">Sessions</div>
        <div className="value">{num(s.sessions)}<small>{num(s.messages)} msgs</small></div>
      </div>
      <div>
        <div className="label">Protected</div>
        <div className="value" style={{ color: pct === 100 ? "#4cc38a" : undefined }}>{pct}%<small>{num(protectedN)} of {num(s.sessions)}</small></div>
        <div className="meter" aria-hidden><i style={{ width: `${pct}%`, background: pct < 60 ? "var(--warn)" : undefined }} /></div>
      </div>
      <div>
        <div className="label">Last backup</div>
        <div className="value" style={{ fontSize: s.lastBackupAt ? 20 : 16 }}>{s.lastBackupAt ? ago(s.lastBackupAt, now) : "Never"}</div>
      </div>
      <div>
        <div className="label">Stored</div>
        <div className="value">{bytes(s.storedBytes)}<small>{num(s.snapshots)} snapshots</small></div>
      </div>
    </div>
  );
}

export function OverviewPage({ nav, onOpen, onAddDevice, backupAll }: {
  nav: (p: string) => void;
  onOpen: (s: Session) => void;
  onAddDevice: () => void;
  backupAll: () => void;
}) {
  const { overview, sessions, jobs } = useData();
  const now = useNow();
  if (!overview) {
    return <div className="page"><div className="strip">{[0, 1, 2, 3, 4].map((i) => <div key={i}><div className="sk" style={{ width: 70 }} /><div className="sk" style={{ width: 50, height: 18, marginTop: 10 }} /></div>)}</div></div>;
  }
  if (overview.devices.length === 0) {
    return (
      <div className="page">
        <div className="panel">
          <Empty icon={<IconDevices size={20} />} title="Connect your first machine"
            action={<button className="btn primary" onClick={onAddDevice}><IconPlus size={14} /> Add a device</button>}>
            Each Linux or macOS machine runs a small agent that finds {toolNames} conversations and keeps them backed up here.
          </Empty>
        </div>
      </div>
    );
  }

  const atRisk = (sessions ?? []).filter((s) => s.present && !s.backupCurrent).sort((a, b) => b.lastAt - a.lastAt);

  return (
    <div className="page">
      <AttentionPanel alerts={overview.alerts ?? []} nav={nav} />
      <StatsStrip />
      <div className="grid-2">
        <section className="panel">
          <div className="panel-head">
            <h2>Backup activity</h2>
            <span className="hint">Snapshots stored per day · last 14 days</span>
          </div>
          <div className="panel-body"><ActivityChart data={overview.activity} /></div>
        </section>

        <section className="panel" style={{ display: "flex", flexDirection: "column" }}>
          <div className="panel-head">
            <h2>Needs a backup</h2>
            {atRisk.length > 0 && <span className="badge warn">{atRisk.length}</span>}
            {atRisk.length > 0 && <button className="btn sm" onClick={backupAll}>Back up {atRisk.length}</button>}
          </div>
          {atRisk.length === 0 ? (
            <div className="empty" style={{ padding: 32, flex: 1, justifyContent: "center" }}>
              <div className="glyph" style={{ color: "#4cc38a" }}><IconShield size={20} /></div>
              <h3>Everything is protected</h3>
              <p>Every session on every device matches its latest backup.</p>
            </div>
          ) : (
            <div style={{ overflow: "auto", maxHeight: 236 }}>
              {atRisk.slice(0, 8).map((s) => (
                <button key={s.deviceId + s.sessionId} className="snap" style={{ gridTemplateColumns: "minmax(0, 1fr) auto", width: "100%", padding: "9px 16px", borderRadius: 0 }} onClick={() => onOpen(s)}>
                  <span style={{ minWidth: 0 }}>
                    <div className="mono" title={s.projectPath} style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", fontSize: 12 }}>{displayPath(s.projectPath, overview.devices.find((d) => d.id === s.deviceId)?.home)}</div>
                    <div className="meta" style={{ display: "flex", gap: 6, minWidth: 0 }}>
                      <span style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", minWidth: 0, flexShrink: 0.15 }}>{s.title || shortId(s.sessionId)}</span>
                      <span style={{ whiteSpace: "nowrap", flexShrink: 1, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis" }}>· {s.deviceName} · {num(s.messageCount)} msgs · {ago(s.lastAt, now)}</span>
                    </div>
                  </span>
                  <BackupBadge s={s} now={now} />
                </button>
              ))}
              {atRisk.length > 8 && (
                <button className="btn ghost" style={{ margin: "4px 8px 8px" }} onClick={() => nav("/sessions?status=risk")}>
                  View all {atRisk.length} <IconArrowRight size={13} />
                </button>
              )}
            </div>
          )}
        </section>
      </div>

      <div className="grid-2">
        <section className="panel">
          <div className="panel-head">
            <h2>Devices</h2>
            <button className="btn sm ghost" onClick={() => nav("/devices")}>Manage <IconArrowRight size={13} /></button>
          </div>
          <div className="table-scroll">
          <table className="data">
            <thead><tr><th className="grow">Device</th><th className="hide-sm">Tools</th><th className="r">Sessions</th><th className="hide-sm">Protection</th><th className="hide-sm">Last backup</th></tr></thead>
            <tbody>
              {overview.devices.map((d) => {
                const total = d.backedUp + d.stale;
                return (
                  <tr key={d.id} onClick={() => nav(`/sessions?device=${d.id}`)}>
                    <td className="grow">
                      <span className="dev-cell">
                        <span className={`dot ${d.online ? "on" : ""}`} />
                        {d.os === "darwin" ? <IconApple size={14} /> : <IconLinux size={14} />}
                        <span style={{ fontWeight: 500 }}>{d.name}</span>
                        <span className="dev-sub">{d.online ? osLabel(d.os) : `offline · seen ${ago(d.lastSeen, now)}`}</span>
                      </span>
                    </td>
                    <td className="hide-sm">{(() => {
                      const ts = [...(d.tools ?? [])].filter((t) => t.present).sort((a, b) => a.name.localeCompare(b.name));
                      const shown = ts.length > 3 ? ts.slice(0, 2) : ts;
                      return <span style={{ display: "inline-flex", alignItems: "center", gap: 10, whiteSpace: "nowrap" }}>
                        {shown.map((t) => <ToolChip key={t.name} tool={t.name} />)}
                        {ts.length > shown.length && <span className="badge neutral" title={ts.map((t) => toolLabel(t.name)).join(", ")}>+{ts.length - shown.length}</span>}
                      </span>;
                    })()}</td>
                    <td className="r num" style={{ color: "var(--text)" }}>{d.sessionCount}</td>
                    <td className="hide-sm" style={{ width: 160 }}>
                      <div className="protect" title={`${d.backedUp} protected, ${d.stale} need a backup`}>
                        {total > 0 && <><i className="a" style={{ width: `${(d.backedUp / total) * 100}%`, borderRadius: d.stale ? undefined : 6 }} />{d.stale > 0 && <i className="b" style={{ width: `${(d.stale / total) * 100}%`, borderRadius: d.backedUp ? "0 6px 6px 0" : 6 }} />}</>}
                      </div>
                    </td>
                    <td className="hide-sm">{ago(d.lastBackup, now)}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          </div>
        </section>

        <section className="panel">
          <div className="panel-head">
            <h2>Recent jobs</h2>
            <button className="btn sm ghost" onClick={() => nav("/jobs")}>All jobs <IconArrowRight size={13} /></button>
          </div>
          {(jobs ?? overview.jobs).length === 0 ? (
            <div className="empty" style={{ padding: 28 }}>
              <div className="glyph"><IconCircleCheck size={20} /></div>
              <p>No jobs yet. Scheduled backups run hourly by default.</p>
            </div>
          ) : (
            (jobs ?? overview.jobs).slice(0, 4).map((j) => <JobRow key={j.id} job={j} compact />)
          )}
        </section>
      </div>
    </div>
  );
}
