import { useEffect, useMemo, useState } from "react";
import { api, type Session, type Snapshot } from "../api";
import { OffsitePanel } from "../components/Offsite";
import { EnvironmentsPanel } from "../components/Environments";
import { ProjectsPanel } from "../components/Projects";
import { StoragePanel } from "../components/Storage";
import { Empty, Select, SkeletonRows, ToolChip } from "../components/ui";
import { bytes, dateTime, num, reasonLabel } from "../format";
import { IconBackups, IconSearch } from "../icons";
import { useData } from "../store";

export function BackupsPage({ onOpen }: { onOpen: (s: Session) => void }) {
  const { sessions, devices, overview } = useData();
  const [snaps, setSnaps] = useState<Snapshot[] | null>(null);
  const [device, setDevice] = useState("");
  const [q, setQ] = useState("");
  const stamp = overview?.stats.snapshots;

  useEffect(() => { api.snapshots({ limit: "1000" }).then(setSnaps).catch(() => setSnaps([])); }, [stamp]);

  const rows = useMemo(() => (snaps ?? []).filter((s) =>
    (!device || s.deviceId === device) && (!q || `${s.projectPath} ${s.title} ${s.sessionId}`.toLowerCase().includes(q.toLowerCase()))), [snaps, device, q]);

  const open = (s: Snapshot) => {
    const live = sessions?.find((x) => x.deviceId === s.deviceId && x.sessionId === s.sessionId && x.tool === s.tool);
    onOpen(live ?? {
      deviceId: s.deviceId, deviceName: s.deviceName, tool: s.tool, sessionId: s.sessionId, projectPath: s.projectPath, title: s.title,
      messageCount: s.messageCount, firstAt: 0, lastAt: s.createdAt, sizeBytes: s.sizeBytes, fingerprint: "", live: false, present: false,
      lastBackupAt: s.createdAt, backupCurrent: true, snapshotCount: 1,
    });
  };

  return (
    <div className="page">
      <StoragePanel onOpen={onOpen} />
      <OffsitePanel />
      <EnvironmentsPanel />
      <ProjectsPanel />
      <div style={{ display: "flex", gap: 8 }}>
        <div className="search"><IconSearch size={14} /><input className="input" placeholder="Filter snapshots" value={q} onChange={(e) => setQ(e.target.value)} /></div>
        <span style={{ flex: 1 }} />
        <Select label="Device" value={device} onChange={setDevice}>
          <option value="">All devices</option>
          {devices.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
        </Select>
      </div>
      <div className="table-wrap">
        <div className="table-scroll">
          <table className="data">
            <thead><tr><th>Taken</th><th className="grow">Project</th><th className="hide-md">Tool</th><th className="hide-sm">From</th><th className="r hide-sm">Messages</th><th className="r">Size</th><th className="hide-md">Reason</th></tr></thead>
            {snaps === null ? <SkeletonRows cols={7} classes={["", "grow", "hide-md", "hide-sm", "hide-sm", "", "hide-md"]} /> : (
              <tbody>
                {rows.slice(0, 400).map((s) => (
                  <tr key={s.id} onClick={() => open(s)}>
                    <td style={{ color: "var(--text)" }}>{dateTime(s.createdAt)}</td>
                    <td className="grow"><div className="cell-project"><span className="path">{s.projectPath}</span>{s.title && <span className="title">{s.title}</span>}</div></td>
                    <td className="hide-md"><ToolChip tool={s.tool} /></td>
                    <td className="hide-sm">{s.deviceName}</td>
                    <td className="r num hide-sm">{num(s.messageCount)}</td>
                    <td className="r num">{bytes(s.sizeBytes)}</td>
                    <td className="hide-md"><span className="badge neutral">{reasonLabel(s.reason)}</span></td>
                  </tr>
                ))}
              </tbody>
            )}
          </table>
        </div>
        {snaps && rows.length === 0 && (
          <Empty icon={<IconBackups size={20} />} title={snaps.length ? "No snapshots match" : "No backups yet"}>
            {snaps.length ? "Try another device or filter." : "Use “Back up all” or wait for the scheduled backup. Each snapshot is a full, restorable copy of one session."}
          </Empty>
        )}
      </div>
    </div>
  );
}
