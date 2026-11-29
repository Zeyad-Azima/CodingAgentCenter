import { useEffect, useState } from "react";
import { api, ApiError, type Offsite, type OffsiteConfig, type OffsiteTest } from "../api";
import { ago, bytes, dateTime, num } from "../format";
import { IconAlert, IconCheck, IconCloud, IconDownload, IconFolder, IconLock, IconRefresh, IconX } from "../icons";
import { useData, useNow, useToast } from "../store";
import { Seg, Spinner, Toggle } from "./ui";

const blank: OffsiteConfig = {
  enabled: true, kind: "s3", endpoint: "", region: "", bucket: "", prefix: "codingagentcenter",
  accessKey: "", secretKey: "", folder: "codingagentcenter", everyHours: 24, keepDays: 30,
};

function inTime(ms: number, now: number) {
  const m = Math.max(0, Math.round((ms - now) / 60000));
  if (m < 1) return "any minute";
  if (m < 60) return `in ${m} min`;
  const h = Math.round(m / 60);
  return h < 48 ? `in ${h} h` : `in ${Math.round(h / 24)} days`;
}

function NumIn({ value, onChange, label, max }: { value: number; onChange: (v: number) => void; label: string; max: number }) {
  return (
    <input className="input num-field" type="number" min={1} max={max} inputMode="numeric" aria-label={label} value={value}
      onChange={(e) => onChange(Math.max(1, Math.min(max, Math.floor(Number(e.target.value) || 1))))} />
  );
}

/** Where + passphrase. Used for the first setup and to change destination. */
function Setup({ info, onDone, onCancel }: { info: Offsite; onDone: (o: Offsite) => void; onCancel?: () => void }) {
  const toast = useToast();
  const { upsertJob } = useData();
  const [c, setC] = useState<OffsiteConfig>(() => ({ ...blank, ...(info.config ?? {}), secretKey: "", enabled: true }));
  const [test, setTest] = useState<OffsiteTest | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState<"" | "test" | "connect">("");
  const [pass, setPass] = useState("");
  const [pass2, setPass2] = useState("");
  const [saved, setSaved] = useState(false);

  const set = <K extends keyof OffsiteConfig>(k: K, v: OffsiteConfig[K]) => { setC({ ...c, [k]: v }); setTest(null); setErr(""); };
  const folderOk = !!info.folderRoot.available;
  const canTest = c.kind === "s3" ? !!(c.bucket && c.accessKey && (c.secretKey || info.hasSecret)) : folderOk;

  const runTest = async () => {
    setBusy("test"); setErr(""); setTest(null);
    try { setTest(await api.offsiteTest(c)); }
    catch (e) { setErr((e as ApiError).message); }
    finally { setBusy(""); }
  };

  const fresh = test && !test.existing;
  const keepKey = test?.existing && test.sameKey;
  const passOk = fresh ? pass.length >= 12 && pass === pass2 && saved : keepKey ? true : pass.length > 0;

  const connect = async () => {
    setBusy("connect"); setErr("");
    try {
      const o = await api.offsiteConnect(c, pass);
      if (o.job) upsertJob(o.job);
      toast({ kind: "ok", title: test?.existing ? "Connected to the off-site copy" : "Off-site copy set up", detail: "The first copy is running now." });
      setPass(""); setPass2("");
      onDone(o);
    } catch (e) { setErr((e as ApiError).message); }
    finally { setBusy(""); }
  };

  return (
    <div className="os-setup">
      <div className="os-step">
        <span className="os-num">1</span>
        <div className="os-step-body">
          <h3>Where should the copy go?</h3>
          <Seg<"s3" | "folder"> label="Destination" value={c.kind === "folder" ? "folder" : "s3"} onChange={(v) => set("kind", v)} options={[
            { value: "s3", label: <><IconCloud size={14} /> S3-compatible storage</> },
            { value: "folder", label: <><IconFolder size={14} /> Folder or drive</> },
          ]} />
          {c.kind !== "folder" ? (
            <>
              <p className="os-help">Amazon S3, Backblaze B2, Cloudflare R2, Wasabi, MinIO and other services that speak S3. Create a bucket and a key that can only use that bucket.</p>
              <div className="os-grid">
                <label className="field os-wide"><span>Endpoint</span>
                  <input className="input" value={c.endpoint} onChange={(e) => set("endpoint", e.target.value)} placeholder="https://s3.eu-central-003.backblazeb2.com" spellCheck={false} autoComplete="off" />
                  <span className="help">Leave empty for Amazon S3.</span>
                </label>
                <label className="field"><span>Region</span>
                  <input className="input" value={c.region} onChange={(e) => set("region", e.target.value)} placeholder={c.endpoint.includes("r2.cloudflarestorage") ? "auto" : "us-east-1"} spellCheck={false} autoComplete="off" />
                </label>
                <label className="field"><span>Bucket</span>
                  <input className="input" value={c.bucket} onChange={(e) => set("bucket", e.target.value)} placeholder="my-backups" spellCheck={false} autoComplete="off" />
                </label>
                <label className="field"><span>Folder in the bucket</span>
                  <input className="input" value={c.prefix} onChange={(e) => set("prefix", e.target.value)} placeholder="optional" spellCheck={false} autoComplete="off" />
                </label>
                <label className="field"><span>Access key ID</span>
                  <input className="input mono" value={c.accessKey} onChange={(e) => set("accessKey", e.target.value)} spellCheck={false} autoComplete="off" />
                </label>
                <label className="field os-wide"><span>Secret access key</span>
                  <input className="input mono" type="password" value={c.secretKey ?? ""} onChange={(e) => set("secretKey", e.target.value)}
                    placeholder={info.hasSecret ? "Saved. Leave empty to keep it." : ""} autoComplete="new-password" spellCheck={false} />
                </label>
              </div>
            </>
          ) : folderOk ? (
            <>
              <p className="os-help">Writes into <code>{info.folderRoot.path}</code> on the server: mount a NAS share or a USB drive there by setting <code>CAC_OFFSITE_DIR</code> in <code>.env</code>.</p>
              <div className="os-grid">
                <label className="field"><span>Folder name</span>
                  <input className="input" value={c.folder} onChange={(e) => set("folder", e.target.value)} placeholder="codingagentcenter" spellCheck={false} autoComplete="off" />
                  <span className="help">{info.folderRoot.path}/{c.folder || ""}</span>
                </label>
              </div>
              {info.folderRoot.sameDisk && (
                <div className="note warn"><IconAlert size={14} /><span>This folder is on the same disk as your backups, so it won't survive that disk failing. Point <code>CAC_OFFSITE_DIR</code> at another drive or a network share.</span></div>
              )}
            </>
          ) : (
            <div className="note warn"><IconAlert size={14} /><span>
              No folder is mounted at <code>{info.folderRoot.path}</code>. Add <code>CAC_OFFSITE_DIR=/path/to/nas-or-usb</code> to <code>.env</code> next to <code>setup.sh</code>, then run <code>./setup.sh update</code>.
            </span></div>
          )}
          <div className="os-row">
            <button className="btn" disabled={!canTest || !!busy} onClick={runTest}>{busy === "test" ? <Spinner /> : null} Test connection</button>
            {test && <span className="os-ok"><IconCheck size={14} /> {test.describe}: writing, reading and deleting work.</span>}
          </div>
        </div>
      </div>

      <div className={`os-step${test ? "" : " off"}`} aria-disabled={!test}>
        <span className="os-num">2</span>
        <div className="os-step-body">
          <h3>{test?.existing ? "Unlock the existing copy" : "Choose a passphrase"}</h3>
          {!test ? (
            <p className="os-help">Test the connection first.</p>
          ) : keepKey ? (
            <p className="os-help">This server already holds the key for the copy there. No passphrase needed.</p>
          ) : test.existing ? (
            <>
              <p className="os-help">This destination already holds an off-site copy{test.createdAt ? <>, made {dateTime(test.createdAt)}</> : null}. Enter its passphrase to connect. Anything only in that copy can then be brought back here.</p>
              <label className="field os-pass"><span>Passphrase</span>
                <input className="input" type="password" value={pass} onChange={(e) => setPass(e.target.value)} autoComplete="current-password" autoFocus />
              </label>
            </>
          ) : (
            <>
              <p className="os-help">Every file is encrypted on this server before it leaves. The storage provider sees only random names and sizes.</p>
              <div className="os-grid">
                <label className="field"><span>Passphrase</span>
                  <input className="input" type="password" value={pass} onChange={(e) => setPass(e.target.value)} autoComplete="new-password" autoFocus />
                  <span className={`help${pass && pass.length < 12 ? " bad" : ""}`}>{pass.length < 12 ? `At least 12 characters${pass ? ` (${12 - pass.length} more)` : ""}. A few random words work well.` : "Long enough."}</span>
                </label>
                <label className="field"><span>Type it again</span>
                  <input className="input" type="password" value={pass2} onChange={(e) => setPass2(e.target.value)} autoComplete="new-password" />
                  {pass2 && pass2 !== pass && <span className="help bad">Doesn't match yet.</span>}
                </label>
              </div>
              <div className="os-warn">
                <IconLock size={16} />
                <div>
                  <b>If this server is lost, the passphrase is the only way to read the copy.</b> It isn't stored anywhere you can get it back from. Keep it in your password manager.
                  <label className="os-check"><input type="checkbox" checked={saved} onChange={(e) => setSaved(e.target.checked)} /> I've saved the passphrase somewhere safe</label>
                </div>
              </div>
            </>
          )}
        </div>
      </div>

      {err && <div className="note warn os-err"><IconAlert size={14} /><span>{err}</span></div>}
      <div className="ret-foot">
        <span className="ret-preview">{test && !test.existing ? "Then the first copy starts. Later copies only send what changed." : ""}</span>
        {onCancel && <button className="btn" onClick={onCancel} disabled={!!busy}>Cancel</button>}
        <button className="btn primary" disabled={!test || !passOk || !!busy} onClick={connect}>
          {busy === "connect" ? <Spinner /> : <IconLock size={14} />} {test?.existing ? "Connect" : "Encrypt and start the first copy"}
        </button>
      </div>
    </div>
  );
}

export function OffsitePanel() {
  const { jobs, upsertJob, overview } = useData();
  const toast = useToast();
  const now = useNow(30000);
  const [info, setInfo] = useState<Offsite | null>(null);
  const [editing, setEditing] = useState(false);
  const [sched, setSched] = useState<{ everyHours: number; keepDays: number } | null>(null);
  const [confirmOff, setConfirmOff] = useState(false);

  const load = () => api.offsite().then((o) => { setInfo(o); if (o.config) setSched({ everyHours: o.config.everyHours, keepDays: o.config.keepDays }); }).catch(() => {});
  const active = jobs?.find((j) => (j.kind === "offsite" || j.kind === "offsite-restore") && (j.status === "running" || j.status === "queued"));
  const lastDone = jobs?.find((j) => j.kind === "offsite" || j.kind === "offsite-restore");
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { load(); }, [active?.id, lastDone?.status, overview?.stats.snapshots]);

  if (!info) return null;
  const st = info.status;
  const c = info.config;

  const start = async (f: () => Promise<import("../api").Job>, what: string) => {
    try { upsertJob(await f()); }
    catch (e) { toast({ kind: "err", title: `Could not start ${what}`, detail: (e as ApiError).message }); }
  };
  const saveSched = async (enabled: boolean, s = sched!) => {
    try {
      const o = await api.offsiteSettings({ enabled, ...s });
      setInfo(o);
      toast({ kind: "ok", title: enabled ? "Off-site schedule saved" : "Automatic off-site copies paused", detail: enabled ? `Every ${s.everyHours} h.` : "Use “Copy now” whenever you like." });
    } catch (e) { toast({ kind: "err", title: "Could not save", detail: (e as ApiError).message }); }
  };
  const disconnect = async () => {
    setConfirmOff(false);
    try { setInfo(await api.offsiteDisconnect()); setEditing(false); toast({ kind: "ok", title: "Off-site copy disconnected", detail: "The files there are untouched." }); }
    catch (e) { toast({ kind: "err", title: "Could not disconnect", detail: (e as ApiError).message }); }
  };

  if (!info.configured || editing) {
    return (
      <section className="panel offsite">
        <div className="panel-head">
          <h2>Off-site copy</h2>
          <span className="muted"><IconLock size={12} /> Encrypted before it leaves</span>
        </div>
        {!info.configured && !editing ? (
          <div className="os-intro">
            <p>Keep an encrypted copy of every backup somewhere else, so a dead disk or a lost server doesn't take your history with it.</p>
            <button className="btn primary" onClick={() => setEditing(true)}><IconCloud size={14} /> Set up off-site copy</button>
          </div>
        ) : (
          <Setup info={info} onDone={(o) => { setInfo(o); setEditing(false); if (o.config) setSched({ everyHours: o.config.everyHours, keepDays: o.config.keepDays }); }}
            onCancel={() => setEditing(false)} />
        )}
      </section>
    );
  }

  const where = c!.kind === "folder" ? (info.path ?? info.folderRoot.path) : `${c!.bucket}${c!.prefix ? "/" + c!.prefix : ""}${c!.endpoint ? " on " + c!.endpoint.replace(/^https?:\/\//, "") : " on Amazon S3"}`;
  const state = active ? "running" : !st.lastAt ? "never" : st.ok ? "ok" : "err";
  const schedDirty = !!sched && !!c && (sched.everyHours !== c.everyHours || sched.keepDays !== c.keepDays);

  return (
    <section className="panel offsite">
      <div className="panel-head">
        <h2>Off-site copy</h2>
        {state === "running" ? <span className="badge live"><Spinner size={11} /> {active!.kind === "offsite-restore" ? "Bringing back" : "Copying"}{active!.total > 1 ? ` ${active!.progress}/${active!.total}` : "…"}</span>
          : state === "ok" ? <span className="badge ok"><IconCheck size={12} /> Up to date</span>
          : state === "err" ? <span className="badge err"><IconX size={12} /> Last copy failed</span>
          : <span className="badge neutral">Not copied yet</span>}
      </div>
      <div className="os-body">
        <div className="os-where">
          {c!.kind === "folder" ? <IconFolder size={16} /> : <IconCloud size={16} />}
          <span className="os-dest" title={where}>{where}</span>
          <span className="os-enc"><IconLock size={12} /> Encrypted with your passphrase</span>
        </div>

        <dl className="os-stats">
          <div><dt>Backups off-site</dt><dd>{num(st.snapshots + st.retired)}<small>{st.retired ? `${num(st.retired)} removed here, kept ${c!.keepDays} days` : `${num(st.sessions)} ${st.sessions === 1 ? "session" : "sessions"}`}</small></dd></div>
          <div><dt>Stored there</dt><dd>{bytes(st.bytes)}<small>{num(st.objects)} encrypted {st.objects === 1 ? "file" : "files"}</small></dd></div>
          <div><dt>Last copy</dt><dd>{st.lastAt ? <span title={dateTime(st.lastAt)}>{ago(st.lastAt, now)}</span> : "—"}
            <small>{st.lastAt && st.ok ? (st.uploaded ? `sent ${num(st.uploaded)} new, ${bytes(st.uploadedBytes)}` : "nothing new to send") : st.lastAt ? "see the job log" : ""}</small></dd></div>
          <div><dt>Next copy</dt><dd>{c!.enabled && info.nextAt ? inTime(info.nextAt, now) : "Paused"}<small>{c!.enabled ? `every ${c!.everyHours} h` : "copy by hand"}</small></dd></div>
        </dl>

        {st.remoteOnly > 0 && !active && (
          <div className="os-bring">
            <IconDownload size={16} />
            <div>
              <b>{num(st.remoteOnly)} {st.remoteOnly === 1 ? "session exists" : "sessions exist"} only in the off-site copy</b> ({bytes(st.remoteOnlyBytes)}).
              {" "}They're not on this server, for example because it was set up fresh. Bringing them back downloads the newest backup of each, checks it, and lists it under Backups, ready to restore to any device.
            </div>
            <button className="btn primary" onClick={() => start(api.offsiteRestore, "bringing back")}><IconDownload size={14} /> Bring them back</button>
          </div>
        )}
        {state === "err" && st.error && <div className="note warn"><IconAlert size={14} /><span>{st.error}</span></div>}
        {st.verified > 0 && state === "ok" && (
          <div className="note ok"><IconCheck size={14} /><span>The last copy downloaded {st.verified === 1 ? "one stored backup" : `${st.verified} stored backups`} at random and checked {st.verified === 1 ? "it decrypts" : "they decrypt"} to the original.</span></div>
        )}

        <label className="ret-toggle">
          <Toggle checked={c!.enabled} onChange={(v) => saveSched(v, sched ?? { everyHours: c!.everyHours, keepDays: c!.keepDays })} label="Copy automatically" />
          <span><span className="t">Copy automatically</span><br />
            <span className="d">Each copy sends only backups that aren't there yet, then a fresh encrypted index.</span></span>
        </label>
        {sched && (
          <p className="ret-rules">
            Copy every <NumIn label="Hours between copies" value={sched.everyHours} max={720} onChange={(v) => setSched({ ...sched, everyHours: v })} /> hours.
            When cleanup removes a backup here, keep it off-site for another <NumIn label="Days to keep removed backups" value={sched.keepDays} max={3650} onChange={(v) => setSched({ ...sched, keepDays: v })} /> days{st.retired > 0 ? <> (<b>{num(st.retired)}</b> kept that way now)</> : null}.
          </p>
        )}

        <div className="ret-foot">
          <span className="ret-preview">{confirmOff ? "This server forgets the destination and its key. The files there stay, and you can connect again later with the passphrase." : ""}</span>
          {confirmOff ? (
            <>
              <button className="btn" onClick={() => setConfirmOff(false)}>Cancel</button>
              <button className="btn danger-solid" onClick={disconnect}>Disconnect</button>
            </>
          ) : schedDirty ? (
            <>
              <button className="btn" onClick={() => setSched({ everyHours: c!.everyHours, keepDays: c!.keepDays })}>Reset</button>
              <button className="btn primary" onClick={() => saveSched(c!.enabled)}>Save</button>
            </>
          ) : (
            <>
              <button className="btn ghost" onClick={() => setConfirmOff(true)} disabled={!!active}>Disconnect</button>
              <button className="btn" onClick={() => setEditing(true)} disabled={!!active}>Change destination</button>
              <button className="btn primary" onClick={() => start(api.offsiteSync, "the off-site copy")} disabled={!!active}>
                {active ? <Spinner /> : <IconRefresh size={14} />} Copy now
              </button>
            </>
          )}
        </div>
      </div>
    </section>
  );
}
