import { useEffect, useMemo, useState } from "react";
import { api, type Device, type EnvBackup, type EnvBackups, type EnvItem, type EnvKind, type EnvMode, type EnvRestoreResult, type EnvScan, type LiveEnv } from "../api";
import { bytes, dateTime, num, reasonLabel, toolLabel } from "../format";
import { IconAlert, IconCheck, IconFolder, IconLayers, IconRestore, IconUpload, IconX } from "../icons";
import { EnvBrowser } from "./EnvBrowser";
import { useData, useHotkey, useToast } from "../store";
import { Seg, Select, Spinner, ToolChip } from "./ui";

type Group = { key: string; deviceId: string; deviceName: string; tool: EnvBackup["tool"]; versions: EnvBackup[]; live?: EnvScan; online: boolean };

const KIND: Record<EnvKind, [string, string, string]> = { // label, one, many
  settings: ["Settings", "settings", "settings"], instructions: ["Instructions", "instructions", "instructions"], skills: ["Skills", "skill", "skills"],
  agents: ["Agents", "agent", "agents"], commands: ["Commands", "command", "commands"], plugins: ["Plugins", "plugin", "plugins"], hooks: ["Hooks", "hooks", "hooks"],
  mcp: ["MCP servers", "MCP server", "MCP servers"], themes: ["Themes & styles", "theme", "themes"], prompts: ["Prompts", "prompt", "prompts"],
  extensions: ["Extensions", "extension", "extensions"], rules: ["Rules", "rules", "rules"],
};

/** "4 skills · 2 plugins · 3 MCP servers · settings" */
function contents(items: EnvItem[]): string[] {
  const counts = new Map<EnvKind, number>();
  const flags = new Set<EnvKind>();
  for (const it of items) {
    if (it.kind === "mcp") counts.set("mcp", (counts.get("mcp") ?? 0) + it.files);
    else if (it.dir && ["skills", "agents", "commands", "plugins", "prompts", "extensions", "themes"].includes(it.kind)) counts.set(it.kind, (counts.get(it.kind) ?? 0) + (it.children?.length ?? 0));
    else flags.add(it.kind);
  }
  const out: string[] = [];
  for (const [k, n] of counts) if (n) out.push(`${num(n)} ${KIND[k][n === 1 ? 1 : 2]}`);
  for (const k of flags) if (!counts.get(k)) out.push(KIND[k][2]);
  return out;
}

/** Backups → Agent environments: each tool's own setup per device, live and backed up, with browse and restore to any device. */
export function EnvironmentsPanel() {
  const { jobs, devices, upsertJob } = useData();
  const toast = useToast();
  const [data, setData] = useState<EnvBackups | null>(null);
  const [live, setLive] = useState<LiveEnv[] | null>(null);
  const [restoring, setRestoring] = useState<Group | null>(null);
  const [browsing, setBrowsing] = useState<Group | null>(null);
  const [starting, setStarting] = useState(false);
  const stamp = jobs?.filter((j) => ["backup", "env-backup", "env-restore", "prune", "offsite-restore"].includes(j.kind) && j.status !== "running" && j.status !== "queued")
    .reduce((m, j) => Math.max(m, j.updatedAt), 0);
  const onlineKey = devices.filter((d) => d.online).map((d) => d.id).sort().join(",");
  useEffect(() => { api.envBackups().then(setData).catch(() => {}); }, [stamp]);
  useEffect(() => { api.envLive().then((r) => setLive(r.devices)).catch(() => setLive([])); }, [onlineKey, stamp]);

  const groups = useMemo(() => {
    const m = new Map<string, Group>();
    const online = new Set(devices.filter((d) => d.online).map((d) => d.id));
    for (const d of live ?? []) {
      for (const sc of d.tools) {
        if (!sc.items.length) continue;
        const key = d.deviceId + "|" + sc.tool;
        m.set(key, { key, deviceId: d.deviceId, deviceName: d.deviceName, tool: sc.tool, versions: [], live: sc, online: d.online });
      }
    }
    for (const b of data?.backups ?? []) { // newest first from the server
      const key = b.deviceId + "|" + b.tool;
      const g = m.get(key) ?? { key, deviceId: b.deviceId, deviceName: b.deviceName, tool: b.tool, versions: [], online: online.has(b.deviceId) };
      g.versions.push(b);
      m.set(key, g);
    }
    return [...m.values()].sort((a, b) => a.deviceName.localeCompare(b.deviceName) || a.tool.localeCompare(b.tool));
  }, [data, live, devices]);

  if (!data) return null;
  const anyOnline = devices.some((d) => d.online);
  const tooOld = (live ?? []).filter((d) => d.error);
  const notBacked = groups.filter((g) => !g.versions.length).length;
  const backupNow = async () => {
    setStarting(true);
    try {
      upsertJob(await api.envBackupNow({}));
      toast({ kind: "info", title: "Backing up agent environments", detail: "Unchanged setups are skipped. Follow it in Jobs." });
    } catch (e) { toast({ kind: "err", title: "Could not start", detail: (e as Error).message }); }
    finally { setStarting(false); }
  };

  return (
    <section className="panel env-panel">
      <div className="panel-head">
        <h2>Agent environments</h2>
        <span className="sub">{groups.length
          ? `${num(groups.length)} ${groups.length === 1 ? "setup" : "setups"}${notBacked ? ` (${num(notBacked)} not backed up)` : ""} · ${num(data.count)} ${data.count === 1 ? "copy" : "copies"} · ${bytes(data.storedBytes)} stored`
          : "Skills, plugins, settings and MCP servers"}</span>
        <span className="grow" />
        {!data.settings.enabled && <span className="badge neutral">Not in scheduled backups</span>}
        <button className="btn sm" disabled={starting || !anyOnline} onClick={backupNow} title={anyOnline ? undefined : "No device is online"}>
          {starting ? <Spinner size={12} /> : <IconUpload size={13} />} Back up now
        </button>
      </div>
      {groups.length === 0 ? (
        <div className="pj-empty">{live === null ? <Spinner size={14} /> : <IconLayers size={16} />}<span>
          {live === null ? "Asking your devices what their agents are set up with…" : <>
            No agent setups found yet. Each tool's own setup (settings, instruction files, skills, agents, commands, plugins, hooks and MCP servers) shows here
            from every online device, and is copied {data.settings.enabled ? "with each backup run" : "when you click Back up now"}. Credentials and conversations are never part of it.</>}
        </span></div>
      ) : (
        <div className="table-scroll">
          <table className="data">
            <thead><tr><th>Tool</th><th className="grow">Contents</th><th className="hide-sm">Device</th><th className="hide-sm">Latest copy</th><th className="r hide-md">Copies</th><th className="r hide-sm">Size</th><th aria-label="Actions" /></tr></thead>
            <tbody>
              {groups.map((g) => {
                const b = g.versions[0] as EnvBackup | undefined;
                const items = g.live?.items ?? b?.items ?? [];
                const c = contents(items);
                const root = g.live?.root ?? b?.root ?? "";
                const secrets = b?.secrets ?? [];
                return (
                  <tr key={g.key} className="no-hover">
                    <td><ToolChip tool={g.tool} /></td>
                    <td className="grow">
                      <div className="cell-project">
                        <span className="env-contents">{c.join(" · ") || "—"}</span>
                        <span className="title mono-path">{root}<span className="show-sm"> · {g.deviceName}{b ? ` · ${dateTime(b.createdAt)}` : " · not backed up"}</span></span>
                      </div>
                    </td>
                    <td className="hide-sm" style={{ whiteSpace: "nowrap" }}>{g.deviceName}{g.live && <span className="env-live" title="Shown live from the device">live</span>}</td>
                    <td className="hide-sm" style={{ color: b ? "var(--text)" : undefined, whiteSpace: "nowrap" }}>{b ? dateTime(b.createdAt) : <span className="env-none">Not backed up</span>}</td>
                    <td className="r num hide-md">{g.versions.length}</td>
                    <td className="r num hide-sm">{b ? bytes(b.sizeBytes) : "—"}</td>
                    <td className="r" style={{ whiteSpace: "nowrap" }}>
                      {!!secrets.length && <span className="env-secret" title={`Looks like it holds keys or tokens:\n${secrets.join("\n")}`}><IconAlert size={13} /></span>}
                      <button className="btn sm ghost" onClick={() => setBrowsing(g)} disabled={!g.online && !g.versions.length}><IconFolder size={13} /> Browse</button>{" "}
                      <button className="btn sm" onClick={() => setRestoring(g)} disabled={!g.versions.length} title={g.versions.length ? undefined : "Back it up first"}><IconRestore size={13} /> Restore</button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {tooOld.length > 0 && <p className="env-note">{tooOld.map((d) => d.deviceName).join(", ")}: {tooOld[0].error?.includes("too old") ? "the agent is too old to show its setup live; update it from Devices." : tooOld[0].error}</p>}
      {restoring && <RestoreEnvDialog group={restoring} onClose={() => setRestoring(null)} />}
      {browsing && <EnvBrowser deviceId={browsing.deviceId} deviceName={browsing.deviceName} tool={browsing.tool} online={browsing.online && !!browsing.live} versions={browsing.versions} onClose={() => setBrowsing(null)} />}
    </section>
  );
}

function RestoreEnvDialog({ group, onClose }: { group: Group; onClose: () => void }) {
  const { devices, upsertJob } = useData();
  const toast = useToast();
  useHotkey("Escape", onClose);
  const online = devices.filter((d: Device) => d.online);
  const [version, setVersion] = useState(group.versions[0].id);
  const backup = group.versions.find((v) => v.id === version) ?? group.versions[0];
  const [device, setDevice] = useState(online.find((d) => d.id !== group.deviceId)?.id ?? online[0]?.id ?? "");
  const [picked, setPicked] = useState<Set<string>>(() => new Set(backup.items.map((i) => i.name)));
  const [mode, setMode] = useState<EnvMode>("add-missing");
  const [plan, setPlan] = useState<EnvRestoreResult | null>(null);
  const [planning, setPlanning] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  // A different copy may have different items: keep what still exists.
  useEffect(() => { setPicked((p) => new Set(backup.items.map((i) => i.name).filter((n) => p.has(n) || p.size === 0))); }, [version]); // eslint-disable-line react-hooks/exhaustive-deps

  const items = [...picked];
  const all = items.length === backup.items.length;
  useEffect(() => {
    if (!device || items.length === 0) { setPlan(null); return; }
    setPlanning(true);
    const t = window.setTimeout(() => {
      api.envRestorePlan(version, { targetDeviceId: device, items: all ? [] : items, mode })
        .then((r) => { setPlan(r.plan); setErr(""); })
        .catch((e) => { setPlan(null); setErr((e as Error).message); })
        .finally(() => setPlanning(false));
    }, 250);
    return () => window.clearTimeout(t);
  }, [version, device, mode, items.sort().join("\n")]); // eslint-disable-line react-hooks/exhaustive-deps

  const tally = (plan?.items ?? []).reduce((a, i) => ({ n: a.n + i.new, c: a.c + i.changed, s: a.s + i.same }), { n: 0, c: 0, s: 0 });
  const willWrite = tally.n + (mode === "replace" ? tally.c : 0);
  const target = devices.find((d) => d.id === device);
  const toggle = (name: string) => setPicked((p) => { const n = new Set(p); if (n.has(name)) n.delete(name); else n.add(name); return n; });

  const go = async () => {
    setBusy(true); setErr("");
    try {
      const j = await api.envRestore(version, { targetDeviceId: device, items: all ? [] : items, mode });
      upsertJob(j);
      toast({ kind: "ok", title: `Restoring the ${toolLabel(group.tool)} setup`, detail: `Onto ${target?.name}. Follow it in Jobs.` });
      onClose();
    } catch (e) { setErr((e as Error).message); }
    finally { setBusy(false); }
  };

  return (
    <div className="overlay" onMouseDown={onClose}>
      <div className="dialog wide" role="dialog" aria-label="Restore agent environment" onMouseDown={(e) => e.stopPropagation()}>
        <div className="dialog-head">
          <div style={{ display: "flex", alignItems: "center" }}>
            <h2 style={{ flex: 1 }}>Restore {toolLabel(group.tool)} environment</h2>
            <button className="btn sm ghost icon" aria-label="Close" onClick={onClose}><IconX size={14} /></button>
          </div>
          <p>From {group.deviceName}. Paths are rewritten for the target, and credentials are never part of a backup, so sign in to {toolLabel(group.tool)} there if you haven't.</p>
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
            <label className="field"><span>Restore onto</span>
              <Select label="Device" value={device} onChange={setDevice}>
                {online.map((d) => <option key={d.id} value={d.id}>{d.name}{d.id === group.deviceId ? " (where it came from)" : ""}</option>)}
              </Select>
            </label>
          )}

          <div className="field">
            <span style={{ display: "flex", justifyContent: "space-between" }}>What to restore
              <button className="link-btn" onClick={() => setPicked(all ? new Set() : new Set(backup.items.map((i) => i.name)))}>{all ? "Clear" : "Select all"}</button>
            </span>
            <div className="env-items">
              {backup.items.map((it) => {
                const r = plan?.items?.find((x) => x.name === it.name);
                return (
                  <label key={it.name} className={`env-item ${picked.has(it.name) ? "on" : ""}`}>
                    <input type="checkbox" checked={picked.has(it.name)} onChange={() => toggle(it.name)} />
                    <span className="env-kind">{KIND[it.kind]?.[0] ?? it.kind}</span>
                    <span className="env-name">
                      <code>{it.kind === "mcp" ? "~/.claude.json" : it.name + (it.dir ? "/" : "")}</code>
                      {!!it.children?.length && <span className="env-children" title={it.children.join(", ")}>{it.children.slice(0, 6).join(", ")}{it.children.length > 6 ? ` +${it.children.length - 6}` : ""}</span>}
                    </span>
                    <span className="env-state">
                      {picked.has(it.name) && r && (r.new || r.changed ? <>
                        {!!r.new && <span className="ok">{num(r.new)} new</span>}
                        {!!r.changed && <span className={mode === "replace" ? "warn" : ""}>{num(r.changed)} {mode === "replace" ? "to replace" : "differ"}</span>}
                      </> : <span className="same"><IconCheck size={12} /> already there</span>)}
                    </span>
                  </label>
                );
              })}
            </div>
          </div>

          <div className="field">
            <span>Files that already exist on {target?.name ?? "the device"}</span>
            <Seg<EnvMode> label="Existing files" value={mode} onChange={setMode} options={[
              { value: "add-missing", label: "Keep them" },
              { value: "replace", label: "Replace changed files" },
            ]} />
          </div>

          <div className="env-plan" aria-live="polite">
            {planning && <span className="pj-checking"><Spinner size={12} /> Checking {target?.name}…</span>}
            {!planning && plan && (
              <>
                <p>
                  {willWrite === 0 ? <>Nothing to write: {target?.name} already has {tally.c && mode === "add-missing" ? "these files (some differ and will be kept)" : "everything selected"}.</>
                    : <>Writes <b>{num(willWrite)}</b> {willWrite === 1 ? "file" : "files"} into <code>{plan.root}</code>{tally.s ? `; ${num(tally.s)} already match` : ""}.</>}
                  {mode === "add-missing" && tally.c > 0 && willWrite > 0 && <> {num(tally.c)} {tally.c === 1 ? "file differs" : "files differ"} and will be kept as they are.</>}
                  {mode === "replace" && tally.c > 0 && <> The {tally.c === 1 ? "file it replaces is" : `${num(tally.c)} files it replaces are`} kept on {target?.name} under <code>~/.config/cac-agent/replaced/</code>.</>}
                </p>
                {!!plan.rewrites?.length && <p className="env-rewrites">Paths rewritten: {plan.rewrites.map((r) => <code key={r}>{r}</code>)}</p>}
                {!!plan.changes?.length && willWrite > 0 && (
                  <ul className="env-changes">
                    {plan.changes.filter((c) => mode === "replace" || c.status === "new").slice(0, 10).map((c) => <li key={c.path}><span className={`tag ${c.status}`}>{c.status === "new" ? "new" : "replace"}</span><code>{c.path}</code></li>)}
                    {plan.changes.length > 10 && <li className="more">…and {num(plan.changes.length - 10)} more</li>}
                  </ul>
                )}
                {plan.running && <div className="note"><IconAlert size={14} /><span>{toolLabel(group.tool)} is running on {target?.name}. Restart it afterwards to load the restored setup{group.tool === "claude-code" ? "; MCP servers are only added while it's closed" : ""}.</span></div>}
                {plan.warnings?.map((w) => <div key={w} className="note warn"><IconAlert size={14} /><span>{w}</span></div>)}
              </>
            )}
          </div>
          {!!backup.secrets?.length && (
            <div className="note warn"><IconAlert size={14} /><span>This copy looks like it holds keys or tokens ({backup.secrets.slice(0, 3).join("; ")}{backup.secrets.length > 3 ? "; …" : ""}). They'll be written to {target?.name ?? "the device"} too.</span></div>
          )}
          {err && <div className="err-text" role="alert">{err}</div>}
        </div>
        <div className="dialog-foot">
          <button className="btn ghost" onClick={onClose}>Cancel</button>
          <button className="btn primary" disabled={busy || planning || !device || items.length === 0 || !plan || willWrite === 0} onClick={go}>
            {busy ? <Spinner /> : <IconRestore size={14} />} Restore
          </button>
        </div>
      </div>
    </div>
  );
}
