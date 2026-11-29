import { useState, type ReactNode } from "react";
import type { Session, Tool } from "../api";
import { ago, toolLabel } from "../format";
import { IconAlert, IconCheck, IconChevron, IconCircleCheck, IconCircleX, IconCopy, IconInfo, IconLoader, IconShield, IconX } from "../icons";
import { copyText, type Toast } from "../store";

export function ToolChip({ tool }: { tool: Tool | string }) {
  return <span className="tool-chip"><i className={tool} />{toolLabel(tool)}</span>;
}

export function BackupBadge({ s, now }: { s: Session; now: number }) {
  if (!s.present) return <span className="badge neutral" title="No longer on the device; restorable from backup">Removed · backed up</span>;
  if (s.live && s.backupCurrent) return <span className="badge live"><span className="dot live" />Live · protected</span>;
  if (s.live) return <span className="badge live"><span className="dot live" />Live</span>;
  if (s.backupCurrent) return <span className="badge ok" title={`Backed up ${ago(s.lastBackupAt, now)}`}><IconShield size={12} />Protected</span>;
  if (s.lastBackupAt) return <span className="badge warn" title={`Last backup ${ago(s.lastBackupAt, now)}`}><IconAlert size={12} />Changed since backup</span>;
  return <span className="badge err"><IconAlert size={12} />Not backed up</span>;
}

export function Select({ value, onChange, children, label }: { value: string; onChange: (v: string) => void; children: ReactNode; label: string }) {
  return (
    <span className="select">
      <select aria-label={label} value={value} onChange={(e) => onChange(e.target.value)}>{children}</select>
      <IconChevron size={14} />
    </span>
  );
}

export function Seg<T extends string>({ value, onChange, options, label }: { value: T; onChange: (v: T) => void; options: { value: T; label: ReactNode }[]; label: string }) {
  return (
    <div className="seg" role="group" aria-label={label}>
      {options.map((o) => (
        <button key={o.value} type="button" aria-pressed={o.value === value} onClick={() => onChange(o.value)}>{o.label}</button>
      ))}
    </div>
  );
}

export function CopyButton({ text, label = "Copy" }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  return (
    <button type="button" className="btn sm ghost icon" aria-label={label} title={label}
      onClick={async () => { if (await copyText(text)) { setDone(true); setTimeout(() => setDone(false), 1400); } }}>
      {done ? <IconCheck size={14} style={{ color: "var(--ok)" }} /> : <IconCopy size={14} />}
    </button>
  );
}

export function Spinner({ size = 14 }: { size?: number }) {
  return <IconLoader size={size} className="spin" />;
}

export function Toasts({ list, dismiss }: { list: Toast[]; dismiss: (id: number) => void }) {
  return (
    <div className="toasts" role="status" aria-live="polite">
      {list.map((t) => (
        <div key={t.id} className={`toast ${t.kind}${t.out ? " out" : ""}`}>
          {t.kind === "ok" ? <IconCircleCheck /> : t.kind === "err" ? <IconCircleX /> : <IconInfo />}
          <div><div className="t">{t.title}</div>{t.detail && <div className="d">{t.detail}</div>}</div>
          <button className="btn sm ghost icon" aria-label="Dismiss" onClick={() => dismiss(t.id)}><IconX size={13} /></button>
        </div>
      ))}
    </div>
  );
}

export function Empty({ icon, title, children, action }: { icon: ReactNode; title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="empty">
      <div className="glyph">{icon}</div>
      <h3>{title}</h3>
      {children && <p>{children}</p>}
      {action && <div style={{ marginTop: 6 }}>{action}</div>}
    </div>
  );
}

/** `classes` mirrors the real columns' responsive classes so hidden columns stay hidden while loading. */
export function SkeletonRows({ cols, rows = 8, classes }: { cols: number; rows?: number; classes?: string[] }) {
  return (
    <tbody>
      {Array.from({ length: rows }, (_, r) => (
        <tr key={r} style={{ cursor: "default" }}>
          {Array.from({ length: cols }, (_, c) => (
            <td key={c} className={classes?.[c]}><div className="sk" style={{ width: c === 1 ? `${55 + ((r * 13) % 35)}%` : `${40 + ((r * 7 + c * 11) % 40)}%`, opacity: 1 - r * 0.09 }} /></td>
          ))}
        </tr>
      ))}
    </tbody>
  );
}

export function Check({ checked, onChange, label }: { checked: boolean | "mixed"; onChange: () => void; label: string }) {
  return (
    <span role="checkbox" tabIndex={0} aria-label={label} aria-checked={checked} className="check"
      onClick={(e) => { e.stopPropagation(); onChange(); }}
      onKeyDown={(e) => { if (e.key === " " || e.key === "Enter") { e.preventDefault(); e.stopPropagation(); onChange(); } }}>
      {checked === "mixed" ? <span style={{ width: 7, height: 1.5, background: "#fff", borderRadius: 1 }} /> : <IconCheck size={11} strokeWidth={2.2} />}
    </span>
  );
}

export function Toggle({ checked, onChange, label }: { checked: boolean; onChange: (v: boolean) => void; label: string }) {
  return <button type="button" role="switch" aria-checked={checked} aria-label={label} className="toggle" onClick={() => onChange(!checked)} />;
}
