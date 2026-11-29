import { useEffect, useState } from "react";
import { api, type ProjectSettings, type Settings } from "../api";
import { Seg, Select, Toggle } from "../components/ui";
import { IconAlert, IconKey } from "../icons";
import { SecuritySection } from "../components/Security";
import { NotificationsSection } from "../components/Alerts";
import { useToast } from "../store";

export function SettingsPage() {
  const [s, setS] = useState<Settings | null>(null);
  const toast = useToast();
  useEffect(() => { api.settings().then(setS).catch(() => {}); }, []);
  if (!s) return <div className="page"><div className="panel" style={{ height: 200 }} /></div>;

  const setInterval = async (v: string) => {
    setS({ ...s, autoBackupMinutes: v });
    try {
      await api.saveSettings({ autoBackupMinutes: Number(v) });
      toast({ kind: "ok", title: Number(v) ? "Schedule updated" : "Scheduled backups turned off" });
    } catch (e) { toast({ kind: "err", title: "Could not save", detail: (e as Error).message }); }
  };

  return (
    <div className="page settings-page">
      <section className="panel settings">
        <div className="panel-head"><h2>Backups and server</h2></div>
        <div className="setting">
          <div><div className="t">Scheduled backups</div><div className="d">Backs up every session that changed since its last snapshot. Unchanged sessions are skipped, so frequent schedules are cheap.</div></div>
          <Select label="Backup interval" value={s.autoBackupMinutes} onChange={setInterval}>
            <option value="0">Off</option>
            <option value="15">Every 15 minutes</option>
            <option value="30">Every 30 minutes</option>
            <option value="60">Every hour</option>
            <option value="360">Every 6 hours</option>
            <option value="1440">Daily</option>
          </Select>
        </div>
        <EnvSettingsRow s={s} setS={setS} />
        <ProjectSettingsRows s={s} setS={setS} />
        <div className="setting">
          <div><div className="t">Keep agents up to date</div><div className="d">After you update the server, each online agent updates itself to the matching build when no job is running. It checks the download against the server's checksum and keeps the previous version next to it. Turn this off to update from the Devices page instead.</div></div>
          <Toggle checked={s.autoUpdateAgents} label="Keep agents up to date" onChange={async (v) => {
            setS({ ...s, autoUpdateAgents: v });
            try { await api.saveSettings({ autoUpdateAgents: v }); toast({ kind: "ok", title: v ? "Agents will update automatically" : "Automatic agent updates off" }); }
            catch (e) { toast({ kind: "err", title: "Could not save", detail: (e as Error).message }); }
          }} />
        </div>
        <div className="setting">
          <div><div className="t">Server addresses for agents</div><div className="d">Offered in install commands; the first is the main one. Change them, and which network interfaces the server listens on, with <code>./setup.sh network</code>.</div></div>
          <div className="addr-values">
            {(s.publicUrls?.length ? s.publicUrls : [{ url: s.publicUrl, label: "" }]).map((u) => (
              <div key={u.url}><code className="setting-value">{u.url}</code>{u.label && <span>{u.label}</span>}</div>
            ))}
          </div>
        </div>
        <div className="setting">
          <div><div className="t">API access</div><div className="d">Keys that let other apps and AI assistants search and read your sessions, with the full API reference and examples.</div></div>
          <a className="btn" href="/api" onClick={(e) => { e.preventDefault(); history.pushState(null, "", "/api"); dispatchEvent(new PopStateEvent("popstate")); }}><IconKey size={14} /> Open API page</a>
        </div>
        <div className="setting">
          <div><div className="t">Data directory</div><div className="d">Index database and content-addressed snapshot store. Back this folder up to keep your backups safe.</div></div>
          <code className="setting-value">{s.dataDir}</code>
        </div>
      </section>
      <NotificationsSection />
      <SecuritySection />
    </div>
  );
}

function EnvSettingsRow({ s, setS }: { s: Settings; setS: (s: Settings) => void }) {
  const toast = useToast();
  const on = s.environments?.enabled ?? true;
  const save = async (v: boolean) => {
    setS({ ...s, environments: { enabled: v } });
    try {
      await api.saveSettings({ environments: { enabled: v } });
      toast({ kind: "ok", title: v ? "Agent environments will be backed up with every run" : "Agent environments are no longer backed up automatically" });
    } catch (e) { setS(s); toast({ kind: "err", title: "Could not save", detail: (e as Error).message }); }
  };
  return (
    <div className="setting">
      <div>
        <div className="t">Back up agent environments</div>
        <div className="d">Keep each tool's own setup from every device: settings, instruction files like <code>CLAUDE.md</code>, skills, agents, commands, plugins, hooks and MCP servers. Unchanged setups are skipped; credential files and conversations are never included. Restore one onto any device from Backups → Agent environments.</div>
      </div>
      <Toggle checked={on} label="Back up agent environments" onChange={save} />
    </div>
  );
}

function ProjectSettingsRows({ s, setS }: { s: Settings; setS: (s: Settings) => void }) {
  const toast = useToast();
  const p = s.projects;
  const save = async (q: Partial<ProjectSettings>, msg?: string) => {
    setS({ ...s, projects: { ...p, ...q } });
    try { await api.saveSettings({ projects: q }); if (msg) toast({ kind: "ok", title: msg }); }
    catch (e) { setS(s); toast({ kind: "err", title: "Could not save", detail: (e as Error).message }); throw e; }
  };
  return (
    <>
      <div className="setting">
        <div>
          <div className="t">Back up project folders</div>
          <div className="d">Also keep a copy of the folder each session works in, with every backup run. Folders that haven't changed since their last copy are skipped, dependency folders like <code>node_modules</code> are left out, and only folders inside the home folder are copied. Restore one from Backups → Project folders.</div>
        </div>
        <Toggle checked={p.enabled} label="Back up project folders" onChange={(v) => save({ enabled: v }, v ? "Project folders will be backed up with the next run" : "Project folders are no longer backed up").catch(() => {})} />
      </div>
      {p.enabled && (
        <>
          <div className="setting sub">
            <div>
              <div className="t">Which files</div>
              <div className="d">{p.mode === "git"
                ? "What git keeps: tracked files, new files that aren't ignored, and .git itself, so history, branches and uncommitted work are included. Folders that aren't git repositories are copied like “All but dependencies”."
                : "Everything except dependency and cache folders, including files .gitignore leaves out, like build output and .env files."}</div>
            </div>
            <Seg<ProjectSettings["mode"]> label="Which files" value={p.mode} onChange={(v) => save({ mode: v }).catch(() => {})} options={[
              { value: "git", label: "Follow .gitignore" },
              { value: "all", label: "All but dependencies" },
            ]} />
          </div>
          <div className="setting sub">
            <div><div className="t">Skip folders larger than</div><div className="d">Measured before compression. Bigger folders are skipped with a note in the job log rather than filling the disk.</div></div>
            <Select label="Size limit" value={String(p.maxMB)} onChange={(v) => save({ maxMB: Number(v) }).catch(() => {})}>
              {[[256, "256 MB"], [1024, "1 GB"], [4096, "4 GB"], [16384, "16 GB"]].map(([v, l]) => <option key={v} value={String(v)}>{l}</option>)}
              {![256, 1024, 4096, 16384].includes(p.maxMB) && <option value={String(p.maxMB)}>{p.maxMB} MB</option>}
            </Select>
          </div>
          <ExcludeRow value={p.exclude ?? []} onSave={async (v) => {
            // Not optimistic: a rejected list must stay in the box to be fixed.
            await api.saveSettings({ projects: { exclude: v } });
            setS({ ...s, projects: { ...p, exclude: v } });
            toast({ kind: "ok", title: v.length ? `Leaving out ${v.length} ${v.length === 1 ? "entry" : "entries"} from project backups` : "Exclude list cleared" });
          }} />
          <div className="setting sub note-row">
            <div className="note warn"><IconAlert size={14} /><span>Project copies hold whatever is in the folder{p.mode === "all" ? ", including .env files and other secrets" : ""}. They're stored on the server like your conversations, and go into the off-site copy encrypted.</span></div>
          </div>
        </>
      )}
    </>
  );
}

const EXCLUDE_EXAMPLE = "dist\n*.log\nbuild/\ndata/raw\n~/scratch";

function ExcludeRow({ value, onSave }: { value: string[]; onSave: (v: string[]) => Promise<void> }) {
  const saved = value.join("\n");
  const [text, setText] = useState(saved);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => setText(saved), [saved]);
  const lines = text.split("\n").map((l) => l.trim()).filter(Boolean);
  const dirty = lines.join("\n") !== saved;
  const submit = async () => {
    setBusy(true); setErr("");
    try { await onSave(lines); } catch (e) { setErr((e as Error).message); } finally { setBusy(false); }
  };
  return (
    <div className="setting sub setting-block exclude-row">
      <div>
        <div className="t">Leave out</div>
        <div className="d">
          One per line, on top of the files above. A name like <code>dist</code> or <code>*.log</code> matches at any depth; a trailing <code>/</code> matches folders only;
          a path like <code>data/raw</code> or <code>./assets</code> starts at the project root. Entries starting with <code>~/</code> or <code>/home/…</code> are folders on the device:
          a project inside one is skipped, and one inside a project is left out of it. Lines starting with <code>#</code> are notes.
        </div>
      </div>
      <textarea className="input mono exclude-input" rows={Math.min(10, Math.max(4, lines.length + 1))} spellCheck={false} placeholder={EXCLUDE_EXAMPLE}
        aria-label="Folders and files to leave out of project backups" value={text}
        onChange={(e) => { setText(e.target.value); setErr(""); }}
        onKeyDown={(e) => { if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && dirty) submit(); }} />
      {err && <div className="err-text" role="alert">{err}</div>}
      {dirty && (
        <div className="exclude-actions">
          <button className="btn ghost sm" onClick={() => { setText(saved); setErr(""); }}>Discard</button>
          <button className="btn primary sm" disabled={busy} onClick={submit}>Save list</button>
        </div>
      )}
    </div>
  );
}
