import type { Job } from "../api";
import { Empty } from "../components/ui";
import { ago, bytes, num } from "../format";
import { IconAlert, IconCheck, IconChevronRight, IconCloud, IconDownload, IconDuplicate, IconFolder, IconJobs, IconLayers, IconMove, IconRefresh, IconRestore, IconTrash, IconUpload, IconX } from "../icons";
import { useData, useNow } from "../store";

type EnvTally = { stored: number; unchanged: number; skipped: number; failed: number; bytes: number };
const envTally = (t: EnvTally) => [t.stored && `${t.stored} stored (${bytes(t.bytes)})`, t.unchanged && `${t.unchanged} unchanged`, t.skipped && `${t.skipped} skipped`, t.failed && `${t.failed} failed`].filter(Boolean).join(", ");

function summary(j: Job): string {
  const r = (j.result ?? {}) as Record<string, number | string | boolean>;
  if (j.kind === "backup") {
    if (j.status === "running" || j.status === "queued") return `${j.progress} of ${j.total || "?"} sessions`;
    const parts: string[] = [];
    if (r.stored) parts.push(`${r.stored} stored (${bytes(Number(r.bytes ?? 0))})`);
    if (r.unchanged) parts.push(`${r.unchanged} unchanged`);
    if (r.failed) parts.push(`${r.failed} failed`);
    if (r.offline) parts.push(`${r.offline} skipped (offline)`);
    const pr = r.projects as unknown as { stored: number; unchanged: number; skipped: number; failed: number } | undefined;
    if (pr && (pr.stored || pr.failed || pr.skipped)) {
      parts.push(`folders: ${[pr.stored && `${pr.stored} stored`, pr.unchanged && `${pr.unchanged} unchanged`, pr.skipped && `${pr.skipped} skipped`, pr.failed && `${pr.failed} failed`].filter(Boolean).join(", ")}`);
    }
    const ev = r.environments as unknown as EnvTally | undefined;
    if (ev && (ev.stored || ev.failed)) parts.push(`environments: ${envTally(ev)}`);
    return parts.join(" · ") || j.error || "Nothing to back up";
  }
  if (j.kind === "env-backup") {
    if (j.status === "running" || j.status === "queued") return j.total ? `Checking ${j.progress} of ${j.total}…` : "Asking the devices…";
    const ev = r as unknown as EnvTally;
    return envTally(ev) || j.error || "Nothing to back up";
  }
  if (j.kind === "env-restore") {
    if (j.status === "running" || j.status === "queued") return "Restoring…";
    if (j.status === "done" || j.status === "partial") {
      const er = r as unknown as { written: number; replaced: number; kept: number };
      return [`Wrote ${num(er.written)} new`, er.replaced && `replaced ${num(er.replaced)}`, er.kept && `${num(er.kept)} left as they were`].filter(Boolean).join(" · ");
    }
    return j.error ?? "";
  }
  if (j.kind === "prune") {
    if (j.status === "running" || j.status === "queued") return "Removing old backups…";
    if (j.status === "done") return r.deleted ? `Removed ${r.deleted} old ${r.deleted === 1 ? "backup" : "backups"} · freed ${bytes(Number(r.freedBytes ?? 0))}` : "Nothing to remove";
    return j.error ?? "";
  }
  if (j.kind === "offsite") {
    if (j.status === "running" || j.status === "queued") return j.total > 1 ? `Encrypting and sending ${j.progress} of ${j.total - 1}…` : "Checking the destination…";
    if (j.status === "done" || j.status === "partial") {
      const sent = Number(r.uploaded ?? 0);
      return `${sent ? `Sent ${sent} new (${bytes(Number(r.uploadedBytes ?? 0))})` : "Nothing new to send"} · ${r.snapshots ?? 0} backups off-site${j.error ? ` · ${j.error}` : ""}`;
    }
    return j.error ?? "";
  }
  if (j.kind === "offsite-restore") {
    if (j.status === "running" || j.status === "queued") return j.total ? `Downloading ${j.progress} of ${j.total}…` : "Reading the off-site index…";
    if (j.status === "done" || j.status === "partial") return r.restored ? `Brought back ${r.restored} ${r.restored === 1 ? "session" : "sessions"} (${bytes(Number(r.bytes ?? 0))})${j.error ? ` · ${j.error}` : ""}` : "Nothing to bring back";
    return j.error ?? "";
  }
  if (j.kind === "agent-update") {
    if (j.status === "running" || j.status === "queued") return `Updating ${j.progress + 1} of ${j.total}…`;
    const u = Number(r.updated ?? 0);
    return u ? `Updated ${u} ${u === 1 ? "agent" : "agents"}${r.failed ? ` · ${r.failed} failed` : ""}` : j.error ?? "";
  }
  if (j.kind === "project-restore") {
    if (j.status === "running" || j.status === "queued") return "Unpacking the folder…";
    if (j.status === "done") {
      const fr = r as unknown as { written: number; existing: number; skipped: boolean };
      return fr.skipped ? "The folder already had files; left as it is" : `Wrote ${num(fr.written)} files${fr.existing ? ` · ${num(fr.existing)} already there` : ""}`;
    }
    return j.error ?? "";
  }
  if (j.kind === "copy" || j.kind === "move") {
    const folder = !!(j.params as { folder?: unknown } | null)?.folder;
    const steps = ["Backing up", ...(folder ? ["Packing the project folder", "Writing the project folder"] : []), "Writing and verifying",
      ...(j.kind === "move" ? ["Removing the original"] : [])];
    if (j.status === "running" || j.status === "queued") return `${steps[Math.min(j.progress, steps.length - 1)]}…`;
    if (j.status === "done") {
      const id = r.newId ? ` · new id ${String(r.sessionId).slice(0, 8)}…` : "";
      const fr = r.folder as unknown as { written: number; skipped: boolean } | undefined;
      const f = fr ? (fr.skipped ? " · folder already there" : ` · folder: ${fr.written} files`) : "";
      if (j.kind === "move") return `Moved and verified; original removed${id}${f}`;
      return r.skipped ? `Target already had an identical copy${f}` : `Copied and verified${id}${f}`;
    }
    return j.error ?? "";
  }
  if (j.status === "done") return r.skipped ? "Already present on target" : r.newId ? `Restored with new id ${String(r.sessionId).slice(0, 8)}…` : "Restored and verified";
  return j.error ?? (j.status === "running" ? "Writing and verifying…" : "");
}

export function JobRow({ job, compact }: { job: Job; compact?: boolean }) {
  const now = useNow(5000);
  const active = job.status === "running" || job.status === "queued";
  const kindIcon = { backup: <IconUpload size={12} />, restore: <IconRestore size={12} />, copy: <IconDuplicate size={12} />, move: <IconMove size={12} />, prune: <IconTrash size={12} />, offsite: <IconCloud size={12} />, "offsite-restore": <IconDownload size={12} />, "agent-update": <IconRefresh size={12} />, "project-restore": <IconFolder size={12} />, "env-backup": <IconLayers size={12} />, "env-restore": <IconLayers size={12} /> }[job.kind];
  const icon = active ? kindIcon
    : job.status === "done" ? <IconCheck size={12} /> : job.status === "failed" ? <IconX size={12} /> : <IconAlert size={12} />;
  const pct = job.total ? Math.round((job.progress / job.total) * 100) : 0;
  return (
    <div className="job">
      <span className={`st ${job.status}`}>{icon}</span>
      <div style={{ minWidth: 0 }}>
        <div className="t">{job.title}</div>
        <div className="m">{summary(job)}</div>
        {active && <div className={`bar${job.total ? "" : " indet"}`}><i style={{ width: job.total ? `${pct}%` : undefined }} /></div>}
        {!compact && job.log.length > 0 && (
          <details>
            <summary><IconChevronRight size={12} /> Log · {job.log.length} lines</summary>
            <div className="joblog">
              {job.log.map((l, i) => (
                <div key={i} className={l.level}><time>{new Date(l.at).toLocaleTimeString()}</time>{l.msg}</div>
              ))}
            </div>
          </details>
        )}
      </div>
      <span className="m" style={{ whiteSpace: "nowrap" }}>{ago(job.createdAt, now)}</span>
    </div>
  );
}

export function JobsPage() {
  const { jobs } = useData();
  return (
    <div className="page">
      <section className="panel">
        {jobs === null ? (
          <div style={{ padding: 16, display: "grid", gap: 14 }}>{[0, 1, 2].map((i) => <div key={i} className="sk" style={{ width: `${60 - i * 10}%` }} />)}</div>
        ) : jobs.length === 0 ? (
          <Empty icon={<IconJobs size={20} />} title="No jobs yet">Backups, restores, copies and moves you start, and the scheduled backups, appear here with their logs.</Empty>
        ) : jobs.map((j) => <JobRow key={j.id} job={j} />)}
      </section>
    </div>
  );
}
