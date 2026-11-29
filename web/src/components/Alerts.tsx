import { useEffect, useRef, useState, type ReactNode } from "react";
import { api, ApiError, type Alert, type AlertChannel, type AlertRules, type Alerts, type ChannelKind } from "../api";
import { ago } from "../format";
import { IconAlert, IconBell, IconCheck, IconPencil, IconPlus, IconSend, IconTrash, IconX } from "../icons";
import { useData, useNow, useToast } from "../store";
import { Seg, Spinner, Toggle } from "./ui";

const KINDS: { value: ChannelKind; label: string }[] = [
  { value: "ntfy", label: "ntfy" },
  { value: "telegram", label: "Telegram" },
  { value: "discord", label: "Discord" },
  { value: "slack", label: "Slack" },
  { value: "email", label: "Email" },
  { value: "webhook", label: "Webhook" },
];
const kindLabel = (k: ChannelKind) => KINDS.find((x) => x.value === k)?.label ?? k;

const HELP: Record<ChannelKind, ReactNode> = {
  ntfy: <>Push notifications to your phone through <a href="https://ntfy.sh" target="_blank" rel="noreferrer">ntfy</a>: install the app, subscribe to a hard-to-guess topic, and paste its address here. Works with your own ntfy server too.</>,
  telegram: <>Create a bot with <b>@BotFather</b> and paste its token. Send the bot a message, then open <code>api.telegram.org/bot&lt;token&gt;/getUpdates</code> to find your chat ID.</>,
  discord: <>In a channel's settings, open <b>Integrations → Webhooks</b>, create one and copy its URL.</>,
  slack: <>Create an <b>Incoming Webhook</b> in a Slack app and copy its URL.</>,
  email: <>Any SMTP server: your mail provider's (with an app password) or a relay on your network.</>,
  webhook: <>Sends a JSON <code>POST</code> with <code>state</code>, <code>title</code>, <code>message</code>, <code>severity</code> and <code>url</code>, for Home Assistant, n8n, Gotify proxies or your own scripts.</>,
};

function destination(c: AlertChannel) {
  switch (c.kind) {
    case "telegram": return `chat ${c.chatId}`;
    case "email": return c.to ?? "";
    default: return c.urlHint ?? "";
  }
}

function NumIn({ value, onCommit, label, max }: { value: number; onCommit: (v: number) => void; label: string; max: number }) {
  const [v, setV] = useState(String(value));
  useEffect(() => setV(String(value)), [value]);
  const commit = () => {
    const n = Math.max(1, Math.min(max, Math.floor(Number(v) || 1)));
    setV(String(n));
    if (n !== value) onCommit(n);
  };
  return (
    <input className="input num-field" type="number" min={1} max={max} inputMode="numeric" aria-label={label} value={v}
      onChange={(e) => setV(e.target.value)} onBlur={commit} onKeyDown={(e) => { if (e.key === "Enter") (e.target as HTMLInputElement).blur(); }} />
  );
}

function Secret({ label, value, onChange, saved, mono = true, placeholder, visible }: { label: string; value: string; onChange: (v: string) => void; saved: boolean; mono?: boolean; placeholder?: string; visible?: boolean }) {
  return (
    <label className="field al-wide"><span>{label}</span>
      <input className={`input${mono ? " mono" : ""}`} type={visible ? "url" : "password"} value={value} onChange={(e) => onChange(e.target.value)}
        placeholder={saved ? "Saved. Leave empty to keep it." : placeholder} autoComplete="new-password" spellCheck={false} />
    </label>
  );
}

function Text({ label, value, onChange, placeholder, wide, help, mono }: { label: string; value: string; onChange: (v: string) => void; placeholder?: string; wide?: boolean; help?: ReactNode; mono?: boolean }) {
  return (
    <label className={`field${wide ? " al-wide" : ""}`}><span>{label}</span>
      <input className={`input${mono ? " mono" : ""}`} value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} spellCheck={false} autoComplete="off" />
      {help && <span className="help">{help}</span>}
    </label>
  );
}

function Editor({ initial, isNew, onSave, onCancel }: { initial: AlertChannel; isNew: boolean; onSave: (c: AlertChannel) => Promise<void>; onCancel: () => void }) {
  const [c, setC] = useState<AlertChannel>({ ...initial, url: "", token: "", password: "" });
  const [busy, setBusy] = useState<"" | "test" | "save">("");
  const [err, setErr] = useState("");
  const [tested, setTested] = useState(false);
  const first = useRef<HTMLDivElement>(null);
  useEffect(() => { first.current?.querySelector("input")?.focus(); }, [c.kind]);
  const set = <K extends keyof AlertChannel>(k: K, v: AlertChannel[K]) => { setC({ ...c, [k]: v }); setErr(""); setTested(false); };
  const sameKind = c.kind === initial.kind && !isNew;
  const urlSaved = sameKind && !!initial.urlHint;

  const test = async () => {
    setBusy("test"); setErr(""); setTested(false);
    try { await api.testAlert(c); setTested(true); }
    catch (e) { setErr((e as ApiError).message); }
    finally { setBusy(""); }
  };
  const save = async () => {
    setBusy("save"); setErr("");
    try { await onSave(c); }
    catch (e) { setErr((e as ApiError).message); setBusy(""); }
  };

  return (
    <div className="al-editor">
      {isNew && <Seg<ChannelKind> label="Channel type" value={c.kind} onChange={(k) => setC({ ...c, kind: k, name: "" })} options={KINDS} />}
      <p className="os-help">{HELP[c.kind]}</p>
      <div className="al-grid" ref={first}>
        {c.kind === "ntfy" && <>
          <Secret label="Topic URL" visible mono={false} value={c.url ?? ""} onChange={(v) => set("url", v)} saved={urlSaved} placeholder="https://ntfy.sh/your-secret-topic" />
          <Secret label="Access token" value={c.token ?? ""} onChange={(v) => set("token", v)} saved={sameKind && !!initial.hasToken && !c.url} placeholder="Only for protected topics" />
        </>}
        {(c.kind === "discord" || c.kind === "slack" || c.kind === "webhook") &&
          <Secret label="Webhook URL" visible mono={false} value={c.url ?? ""} onChange={(v) => set("url", v)} saved={urlSaved}
            placeholder={c.kind === "discord" ? "https://discord.com/api/webhooks/…" : c.kind === "slack" ? "https://hooks.slack.com/services/…" : "https://"} />}
        {c.kind === "telegram" && <>
          <Secret label="Bot token" value={c.token ?? ""} onChange={(v) => set("token", v)} saved={sameKind && !!initial.hasToken} placeholder="123456789:AA…" />
          <Text label="Chat ID" mono value={c.chatId ?? ""} onChange={(v) => set("chatId", v.trim())} placeholder="123456789" />
        </>}
        {c.kind === "email" && <>
          <Text label="SMTP server" value={c.host ?? ""} onChange={(v) => set("host", v.trim())} placeholder="smtp.fastmail.com" />
          <label className="field"><span>Security</span>
            <Seg<"starttls" | "tls" | "none"> label="Security" value={c.security ?? "starttls"} onChange={(v) => setC({ ...c, security: v, port: { starttls: 587, tls: 465, none: 25 }[v] })}
              options={[{ value: "starttls", label: "STARTTLS" }, { value: "tls", label: "TLS" }, { value: "none", label: "None" }]} />
          </label>
          <label className="field"><span>Port</span>
            <input className="input" type="number" inputMode="numeric" value={c.port || ""} placeholder={String({ starttls: 587, tls: 465, none: 25 }[c.security ?? "starttls"])}
              onChange={(e) => set("port", Math.max(0, Math.min(65535, Math.floor(Number(e.target.value) || 0))))} />
          </label>
          <Text label="Username" value={c.username ?? ""} onChange={(v) => set("username", v)} placeholder="Optional" />
          <Secret label="Password" mono={false} value={c.password ?? ""} onChange={(v) => set("password", v)}
            saved={sameKind && !!initial.hasPassword && c.host === initial.host && c.username === initial.username} />
          <Text label="From" value={c.from ?? ""} onChange={(v) => set("from", v)} placeholder="CodingAgentCenter <cac@example.com>" />
          <Text label="To" value={c.to ?? ""} onChange={(v) => set("to", v)} placeholder="you@example.com" help="Separate several addresses with commas." />
        </>}
        <Text label="Name" value={c.name} onChange={(v) => set("name", v)} placeholder={kindLabel(c.kind)} />
      </div>
      {err && <div className="note warn" role="alert"><IconAlert size={14} /><span>{err}</span></div>}
      <div className="os-row">
        <button className="btn" onClick={test} disabled={!!busy}>{busy === "test" ? <Spinner /> : <IconSend size={14} />} Send a test</button>
        {tested && <span className="os-ok"><IconCheck size={14} /> Sent. Check that it arrived.</span>}
        <span style={{ flex: 1 }} />
        <button className="btn ghost" onClick={onCancel} disabled={busy === "save"}>Cancel</button>
        <button className="btn primary" onClick={save} disabled={!!busy}>{busy === "save" ? <Spinner /> : null} {isNew ? "Add channel" : "Save"}</button>
      </div>
    </div>
  );
}

function ChannelRow({ c, now, onToggle, onEdit, onRemove }: { c: AlertChannel; now: number; onToggle: (v: boolean) => void; onEdit: () => void; onRemove: () => void }) {
  const [confirm, setConfirm] = useState(false);
  const failing = !!c.lastError && (c.lastErrorAt ?? 0) > (c.lastSentAt ?? 0);
  return (
    <div className="al-chan">
      <span className={`al-kind k-${c.kind}`} aria-hidden>{kindLabel(c.kind).slice(0, 2)}</span>
      <div className="al-chan-main">
        <div className="t">{c.name}{c.name !== kindLabel(c.kind) && <span className="al-sub">{kindLabel(c.kind)}</span>}</div>
        <div className="d mono">{destination(c)}</div>
        {failing ? <div className="al-status err"><IconAlert size={12} /> Last delivery failed {ago(c.lastErrorAt!, now)}: {c.lastError}</div>
          : c.lastSentAt ? <div className="al-status">Last sent {ago(c.lastSentAt, now)}</div> : null}
      </div>
      <div className="al-chan-actions">
        {confirm ? <>
          <span className="al-confirm">Remove?</span>
          <button className="btn sm danger" onClick={onRemove}>Remove</button>
          <button className="btn sm ghost" onClick={() => setConfirm(false)}>Keep</button>
        </> : <>
          <button className="btn sm ghost icon" aria-label={`Edit ${c.name}`} title="Edit" onClick={onEdit}><IconPencil size={14} /></button>
          <button className="btn sm ghost icon" aria-label={`Remove ${c.name}`} title="Remove" onClick={() => setConfirm(true)}><IconTrash size={14} /></button>
          <Toggle checked={c.enabled} onChange={onToggle} label={`Send to ${c.name}`} />
        </>}
      </div>
    </div>
  );
}

function History({ list, now }: { list: Alert[]; now: number }) {
  if (list.length === 0) return <div className="al-none">Nothing has needed attention yet.</div>;
  return (
    <ul className="al-hist">
      {list.slice(0, 12).map((a) => (
        <li key={a.id}>
          <span className={`al-dot ${a.resolvedAt ? "ok" : a.severity}`} aria-hidden />
          <span className="al-hist-t">{a.title}</span>
          <span className="al-hist-m">
            {a.resolvedAt ? (a.resolvedBy === "dismissed" ? "dismissed" : "fixed") + ` ${ago(a.resolvedAt, now)}` : <b>open</b>} · {ago(a.createdAt, now)}
          </span>
        </li>
      ))}
    </ul>
  );
}

export function NotificationsSection() {
  const [st, setSt] = useState<Alerts | null>(null);
  const [edit, setEdit] = useState<{ c: AlertChannel; isNew: boolean } | null>(null);
  const toast = useToast();
  const now = useNow(30_000);
  const { overview } = useData();
  const load = () => api.alerts().then(setSt).catch(() => {});
  useEffect(() => { load(); }, [overview]); // overview refreshes on every alert event

  if (!st) return <section className="panel" style={{ height: 220 }} />;

  const save = async (channels: AlertChannel[], rules: AlertRules = st.rules) => {
    const next = await api.saveAlerts({ channels, rules });
    setSt(next);
    return next;
  };
  const saveQuiet = async (channels: AlertChannel[], rules: AlertRules, title: string) => {
    try { await save(channels, rules); toast({ kind: "ok", title }); }
    catch (e) { toast({ kind: "err", title: "Could not save", detail: (e as Error).message }); load(); }
  };
  const setRule = <K extends keyof AlertRules>(k: K, v: AlertRules[K]) => {
    const rules = { ...st.rules, [k]: v };
    setSt({ ...st, rules });
    saveQuiet(st.channels, rules, "Notification rules saved");
  };
  const onSaveChannel = async (c: AlertChannel) => {
    const list = edit?.isNew ? [...st.channels, c] : st.channels.map((x) => (x.id === c.id ? c : x));
    await save(list);
    toast({ kind: "ok", title: edit?.isNew ? `${c.name || kindLabel(c.kind)} added` : "Channel saved" });
    setEdit(null);
  };
  const r = st.rules;
  const anyOn = st.channels.some((c) => c.enabled);

  return (
    <section className="panel settings al">
      <div className="panel-head">
        <h2>Notifications</h2>
        {st.active.length > 0 && <span className="badge warn"><IconAlert size={12} /> {st.active.length} open</span>}
      </div>

      <div className="setting setting-block">
        <div className="setting-row">
          <div>
            <div className="t">Where to send them</div>
            <div className="d">Problems also appear on the Overview page. Add a channel to hear about them when you're not looking.</div>
          </div>
          {!edit && <button className="btn" onClick={() => setEdit({ c: { id: "", kind: "ntfy", name: "", enabled: true }, isNew: true })}><IconPlus size={14} /> Add channel</button>}
        </div>
        {st.channels.length > 0 && (
          <div className="al-chans">
            {st.channels.map((c) => edit && !edit.isNew && edit.c.id === c.id
              ? <Editor key={c.id} initial={c} isNew={false} onSave={onSaveChannel} onCancel={() => setEdit(null)} />
              : <ChannelRow key={c.id} c={c} now={now}
                  onToggle={(v) => saveQuiet(st.channels.map((x) => (x.id === c.id ? { ...x, enabled: v } : x)), r, v ? `${c.name} turned on` : `${c.name} paused`)}
                  onEdit={() => setEdit({ c, isNew: false })}
                  onRemove={() => saveQuiet(st.channels.filter((x) => x.id !== c.id), r, `${c.name} removed`)} />)}
          </div>
        )}
        {edit?.isNew && <Editor key="new" initial={edit.c} isNew onSave={onSaveChannel} onCancel={() => setEdit(null)} />}
        {st.channels.length > 0 && !anyOn && <div className="note warn"><IconAlert size={14} /><span>Every channel is paused, so nothing will be sent.</span></div>}
      </div>

      <div className="setting">
        <div><div className="t">A job fails</div><div className="d">Backups, restores, copies and moves, cleanup and off-site copies. A repeat failure doesn't notify again until one succeeds.</div></div>
        <Toggle checked={r.jobFailed} onChange={(v) => setRule("jobFailed", v)} label="Notify when a job fails" />
      </div>
      <div className="setting">
        <div><div className="t">A device is offline for <NumIn value={r.offlineHours} max={720} label="Hours offline" onCommit={(v) => setRule("offlineHours", v)} /> hours</div>
          <div className="d">While its agent is disconnected, nothing on that machine gets backed up.</div></div>
        <Toggle checked={r.deviceOffline} onChange={(v) => setRule("deviceOffline", v)} label="Notify when a device is offline" />
      </div>
      <div className="setting">
        <div><div className="t">Changes go unbacked-up for <NumIn value={r.staleHours} max={720} label="Hours without backup" onCommit={(v) => setRule("staleHours", v)} /> hours</div>
          <div className="d">Counts sessions on online devices only; offline devices have their own alert.</div></div>
        <Toggle checked={r.backupStale} onChange={(v) => setRule("backupStale", v)} label="Notify when changes are not backed up" />
      </div>
      <div className="setting">
        <div><div className="t">The backup disk has less than <NumIn value={r.diskPercent} max={50} label="Percent free" onCommit={(v) => setRule("diskPercent", v)} />% free</div>
          <div className="d">Checked every minute on the server's data folder.</div></div>
        <Toggle checked={r.diskLow} onChange={(v) => setRule("diskLow", v)} label="Notify when the disk is low" />
      </div>
      <div className="setting">
        <div><div className="t">Also tell me when it's fixed</div><div className="d">Sends a short "resolved" message when a device reconnects, a job succeeds again, and so on.</div></div>
        <Toggle checked={r.resolved} onChange={(v) => setRule("resolved", v)} label="Notify when problems are resolved" />
      </div>

      <div className="setting setting-block">
        <div className="t"><IconBell size={14} /> Recent alerts</div>
        <History list={st.recent} now={now} />
      </div>
    </section>
  );
}

/** Open problems, shown at the top of Overview. */
export function AttentionPanel({ alerts, nav }: { alerts: Alert[]; nav: (p: string) => void }) {
  const { refresh } = useData();
  const toast = useToast();
  const now = useNow();
  const [gone, setGone] = useState<string[]>([]);
  const list = alerts.filter((a) => !gone.includes(a.id));
  if (list.length === 0) return null;
  const dismiss = async (a: Alert) => {
    setGone((g) => [...g, a.id]);
    try { await api.dismissAlert(a.id); refresh(["overview"]); }
    catch (e) { setGone((g) => g.filter((x) => x !== a.id)); toast({ kind: "err", title: "Could not dismiss", detail: (e as Error).message }); }
  };
  return (
    <section className="panel attention" aria-label="Needs attention">
      <div className="panel-head">
        <h2>Needs attention</h2>
        <span className="hint">Clears by itself once fixed</span>
      </div>
      {list.map((a) => (
        <div key={a.id} className={`att ${a.severity}`}>
          {a.severity === "error" ? <IconX size={14} className="att-ic" /> : <IconAlert size={14} className="att-ic" />}
          <div className="att-main">
            <div className="t">{a.title}</div>
            {a.body && <div className="d" title={a.body}>{a.body.split("\n")[0]}</div>}
          </div>
          <span className="att-when">{ago(a.createdAt, now)}</span>
          <div className="att-actions">
            {a.link && <button className="btn sm" onClick={() => nav(a.link)}>Open</button>}
            <button className="btn sm ghost" title={a.kind === "job" ? "Hide until the next failure" : "Hide until this clears and happens again"} onClick={() => dismiss(a)}>Dismiss</button>
          </div>
        </div>
      ))}
    </section>
  );
}
